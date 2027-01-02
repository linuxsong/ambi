package text

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"reflect"
	"slices"
	"time"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/linuxsong/ambi/internal/sha256"
)

var (
	errFontChanged      = errors.New("text: registered font file changed")
	errFontSystemClosed = errors.New("text: font system is closed")
	tagCBDT             = ot.MustNewTag("CBDT")
	tagSbix             = ot.MustNewTag("sbix")
)

const fpWindowBytes = 256

// A file registration and all its faces, twins and optical sizes share
// one description of the version inspected at registration.
// modTime and digest are read and written only under FontSystem.mu;
// a complete digest is recorded on first load or verified touch so initial
// ReaderAt registration stays limited to metadata and fingerprint windows.
type fontSource struct {
	fsys                  iofs.FS
	path                  string
	modTime               time.Time
	size                  int64
	fingerprint, metadata [32]byte
	digest                *[32]byte
}

type registeredBlob struct {
	data     []byte      // RegisterFont or a streaming file
	source   *fontSource // ReaderAt registration
	families []string
	recs     []*faceRec
}

func digestReaderAt(ra io.ReaderAt, size int64) *[32]byte {
	h := sha256.New()
	if n, err := io.Copy(h, io.NewSectionReader(ra, 0, size)); err != nil || n != size {
		return nil
	}
	sum := h.Sum256()
	return &sum
}

type parsedAppFace struct {
	desc  faceDesc
	index int
	cm    font.Cmap
	color ColorFormat
}

// Generation returns the font system's lock-free generation counter. Every
// call to RegisterFont, RegisterFontFS, or SetLanguages that changes active
// faces or preferred languages increments the counter so higher layers can
// invalidate derived layout keys without acquiring FontSystem.mu.
func (fs *FontSystem) Generation() uint64 {
	if fs == nil {
		return 0
	}
	return fs.gen.Load()
}

// RegisterFont registers all faces in data (TTF, OTF, TTC, OTC, or WOFF 1.0)
// for explicit selection via Style.Family / Run.Family and returns their unique
// family names in discovery order. Re-registering identical bytes while its
// faces are still active is idempotent except that failed lazy loads can
// retry. Re-registering data also restores replaced faces. Callers must not
// modify data after calling RegisterFont.
func (fs *FontSystem) RegisterFont(data []byte) ([]string, error) {
	if len(data) == 0 {
		return nil, errors.New("text: register font: empty font data")
	}
	if isWOFF2Magic(data) {
		return nil, errWOFF2Unsupported
	}
	fp := fingerprintFontBytes(data)
	// Keep repeated byte registrations off the metadata parsing path.
	fs.mu.Lock()
	if fs.closed {
		fs.mu.Unlock()
		return nil, errFontSystemClosed
	}
	for _, b := range fs.registeredBlobs[fp] {
		if bytes.Equal(b.data, data) {
			if fs.reactivateBlobIfNeededLocked(&b) {
				fs.invalidateAfterRegisterLocked()
			}
			fs.mu.Unlock()
			return slices.Clone(b.families), nil
		}
	}
	fs.mu.Unlock()
	return fs.registerAppFont(registeredBlob{data: data}, ot.NewSlicedResource(data), fp)
}

// RegisterFontFS registers all font files in fsys matching patterns (using
// fs.Glob). When an opened fs.File implements io.ReaderAt, only
// metadata tables and cmap are read during registration. Partial failures keep
// valid files registered and return their family names alongside errors.Join.
func (fs *FontSystem) RegisterFontFS(fsys iofs.FS, patterns ...string) ([]string, error) {
	if fsys == nil {
		return nil, errors.New("text: register font fs: nil filesystem")
	}
	if len(patterns) == 0 {
		return nil, errors.New("text: register font fs: no patterns provided")
	}

	var files []string
	seenPaths := map[string]bool{}
	var errs []error
	for _, pat := range patterns {
		matches, err := iofs.Glob(fsys, pat)
		if err != nil {
			errs = append(errs, fmt.Errorf("text: register font fs %q: %w", pat, err))
			continue
		}
		for _, p := range matches {
			if seenPaths[p] {
				continue
			}
			seenPaths[p] = true
			fi, err := iofs.Stat(fsys, p)
			if err != nil {
				errs = append(errs, fmt.Errorf("text: register font fs %q: %w", p, err))
				continue
			}
			if fi.IsDir() {
				continue
			}
			files = append(files, p)
		}
	}
	if len(files) == 0 {
		if len(errs) > 0 {
			return nil, errors.Join(errs...)
		}
		return nil, errors.New("text: register font fs: no files matched")
	}

	var families []string
	seenFam := map[string]bool{}
	addFamilies := func(fams []string) {
		for _, fam := range fams {
			if !seenFam[fam] {
				seenFam[fam] = true
				families = append(families, fam)
			}
		}
	}

	for _, f := range files {
		fams, err := fs.registerOneFSFile(fsys, f)
		if err != nil {
			errs = append(errs, err)
			if errors.Is(err, errFontSystemClosed) {
				break
			}
			continue
		}
		addFamilies(fams)
	}
	return families, errors.Join(errs...)
}

func (fs *FontSystem) registerOneFSFile(fsys iofs.FS, p string) (fams []string, err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("text: register font %q: %w", p, err)
		}
	}()
	file, err := fsys.Open(p)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if ra, ok := file.(io.ReaderAt); ok {
		fi, err := file.Stat()
		if err != nil {
			return nil, err
		}
		res := io.NewSectionReader(ra, 0, fi.Size())
		var hdr [4]byte
		if _, err := res.ReadAt(hdr[:], 0); err == nil && isWOFF2Magic(hdr[:]) {
			return nil, errWOFF2Unsupported
		}
		fp, ok := fingerprintReaderAt(res)
		if !ok {
			return nil, errors.New("cannot fingerprint font")
		}
		// Hash a touched file outside the lock. Even if the previous version
		// was never loaded, retain the new digest so subsequent touches can
		// be verified without loading any faces.
		var digest *[32]byte
		if fs.needsTouchDigest(fp, fsys, p, res.Size(), fi.ModTime()) {
			digest = digestReaderAt(ra, res.Size())
		}
		src := &fontSource{fsys: fsys, path: p, modTime: fi.ModTime(), size: res.Size(), fingerprint: fp, digest: digest}
		return fs.registerAppFont(registeredBlob{source: src}, res, fp)
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}
	return fs.RegisterFont(data)
}

func (fs *FontSystem) needsTouchDigest(fp [32]byte, fsys iofs.FS, path string, size int64, modTime time.Time) bool {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed {
		return false
	}
	for _, b := range fs.registeredBlobs[fp] {
		if b.source != nil && b.source.size == size && b.source.path == path && sameFS(b.source.fsys, fsys) {
			return !b.source.modTime.Equal(modTime)
		}
	}
	return false
}

// registerAppFont inspects the caller's resource without holding mu. Only
// the final slot changes and cache invalidation are committed under the lock.
func (fs *FontSystem) registerAppFont(blob registeredBlob, res ot.Resource, fp [32]byte) ([]string, error) {
	lds, err := ot.NewLoaders(res)
	if err != nil {
		return nil, fmt.Errorf("text: register font: %w", err)
	}
	if len(lds) == 0 {
		return nil, errors.New("text: register font: no faces found")
	}
	if blob.source != nil {
		blob.source.metadata = computeLoadersMetaDigest(lds)
	}

	parsed := make([]parsedAppFace, 0, len(lds))
	var buf []byte
	for i, ld := range lds {
		cm, err := readCmapFromLoader(ld)
		if err != nil {
			return nil, fmt.Errorf("text: register font face %d cmap: %w", i, err)
		}
		var d faceDesc
		d, buf = describeLoader(ld, buf)
		if d.family == "" {
			return nil, fmt.Errorf("text: register font face %d: missing font family name", i)
		}
		parsed = append(parsed, parsedAppFace{
			desc:  d,
			index: i,
			cm:    cm,
			color: detectColorFormat(ld),
		})
	}

	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed {
		return nil, errFontSystemClosed
	}
	match := fs.matchBlobLocked(fp, &blob, res, lds)
	if fs.closed {
		return nil, errFontSystemClosed
	}
	changed := false
	if blob.source != nil && (match == nil || match.source == nil || !match.source.sameFile(blob.source)) {
		changed = fs.retireFileLocked(blob.source)
	}
	if match != nil {
		if fs.reactivateBlobIfNeededLocked(match) || changed {
			fs.invalidateAfterRegisterLocked()
		}
		return slices.Clone(match.families), nil
	}
	fs.nextAppID++
	srcPath := fmt.Sprintf("app:%d", fs.nextAppID)
	if blob.source != nil {
		srcPath = fmt.Sprintf("appfs:%d:%s", fs.nextAppID, blob.source.path)
	}
	seenFam := map[string]bool{}
	sawExhausted := false
	for _, pf := range parsed {
		famKey := familyKey(pf.desc.family)
		// Generic family names are reserved and cannot be overridden by app fonts.
		if isGenericFamily(famKey) {
			continue
		}
		cmEntry := &cmapEntry{cm: pf.cm}
		faceRecs := expandFaceRecs(pf.desc, srcPath, pf.index)
		list := fs.appFamilies[famKey]
		registeredAny := false
		for _, rec := range faceRecs {
			rec.data, rec.source = blob.data, blob.source
			rec.cmap = cmEntry
			rec.color = pf.color
			reg := fs.register(rec)
			if reg == nil || reg.id == 0 {
				sawExhausted = true
				continue
			}
			registeredAny = true
			var faceChanged bool
			list, faceChanged = attachAppFace(list, reg)
			if faceChanged {
				changed = true
			}
			// Keep only the latest winning faceRec per slot so intra-TTC overrides
			// stay idempotent when reactivating the blob later.
			blob.recs = upsertResourceRec(blob.recs, famKey, reg)
		}
		if registeredAny {
			if !seenFam[pf.desc.family] {
				seenFam[pf.desc.family] = true
				blob.families = append(blob.families, pf.desc.family)
			}
			fs.appFamilies[famKey] = list
		}
	}
	if !sawExhausted || len(blob.recs) > 0 {
		fs.registeredBlobs[fp] = append(fs.registeredBlobs[fp], blob)
	}
	if changed {
		fs.invalidateAfterRegisterLocked()
	}
	if sawExhausted {
		if len(blob.recs) == 0 {
			return nil, errFaceIDExhausted
		}
		return slices.Clone(blob.families), errFaceIDExhausted
	}
	return slices.Clone(blob.families), nil
}

// Compare a snapshot: another registration may replace or remove bucket
// entries during an external ReadAt, Open, Stat or Close.
func (fs *FontSystem) matchBlobLocked(fp [32]byte, blob *registeredBlob, res ot.Resource, lds []*ot.Loader) *registeredBlob {
retry:
	for {
		id, bucket := fs.nextAppID, fs.registeredBlobs[fp]
		for _, old := range bucket {
			// The file may have been restored after a failed lazy load.
			// A cached failure cannot serve the new registration.
			if old.source != nil && slices.ContainsFunc(old.recs, func(r *faceRec) bool { return r.err != nil }) {
				continue
			}
			equal := fs.sameBlobLocked(&old, blob, res, lds)
			if fs.closed {
				return nil
			}
			if fs.nextAppID != id || len(bucket) != len(fs.registeredBlobs[fp]) {
				continue retry
			}
			if equal {
				if old.source != nil && slices.ContainsFunc(old.recs, func(r *faceRec) bool { return r.err != nil }) {
					continue
				}
				return &old
			}
		}
		return nil
	}
}

func (s *fontSource) sameFile(other *fontSource) bool {
	return s.path == other.path && sameFS(s.fsys, other.fsys)
}

// A changed file can move to a different fingerprint bucket and lose
// faces. Detach only its own unloaded winners. Already published faces
// remain usable, including by previously submitted frames.
func (fs *FontSystem) retireFileLocked(src *fontSource) bool {
	changed := false
	for fp, bucket := range fs.registeredBlobs {
		keep := slices.DeleteFunc(bucket, func(b registeredBlob) bool {
			if b.source == nil || !b.source.sameFile(src) {
				return false
			}
			for _, r := range b.recs {
				if r.face != nil {
					continue
				}
				k := familyKey(r.family)
				list := fs.appFamilies[k]
				if i := slices.Index(list, r); i >= 0 {
					fs.appFamilies[k] = slices.Delete(list, i, i+1)
					if len(fs.appFamilies[k]) == 0 {
						delete(fs.appFamilies, k)
					}
					changed = true
				}
			}
			return true
		})
		if len(keep) == 0 {
			delete(fs.registeredBlobs, fp)
		} else if len(keep) != len(bucket) {
			fs.registeredBlobs[fp] = keep
		}
	}
	return changed
}

func upsertResourceRec(recs []*faceRec, famKey string, reg *faceRec) []*faceRec {
	for i, old := range recs {
		if familyKey(old.family) == famKey &&
			old.weight == reg.weight && old.width == reg.width && old.slant == reg.slant {
			recs[i] = reg
			return recs
		}
	}
	return append(recs, reg)
}

func attachAppFace(list []*faceRec, reg *faceRec) ([]*faceRec, bool) {
	for i, old := range list {
		if old.weight == reg.weight && old.width == reg.width && old.slant == reg.slant {
			if old == reg {
				return list, false
			}
			list[i] = reg
			return list, true
		}
	}
	return append(list, reg), true
}

func (fs *FontSystem) reactivateBlobIfNeededLocked(b *registeredBlob) bool {
	changed := false
	for _, reg := range b.recs {
		famKey := familyKey(reg.family)
		if isGenericFamily(famKey) {
			continue
		}
		var faceChanged bool
		fs.appFamilies[famKey], faceChanged = attachAppFace(fs.appFamilies[famKey], reg)
		if faceChanged {
			changed = true
		}
		// A lazy load can fail after metadata registration. Only revisit
		// derived faces (including synthetic styles) on a negative cache hit.
		p := fs.fonts[fontKey{reg.path, reg.index}]
		if p != nil && (p.err != nil || p.shapingErr != nil) {
			p.err, p.shapingErr = nil, nil
			for k, r := range fs.recs {
				if k.path == reg.path && k.index == reg.index && r.err != nil {
					closeFaceRec(r)
					r.loaded, r.err = false, nil
				}
			}
			changed = true
		}
	}
	return changed
}

func (fs *FontSystem) invalidateAfterRegisterLocked() {
	for _, ch := range fs.chains {
		if ch != nil && ch.query != nil {
			ch.query.close()
			ch.query = nil
		}
	}
	clear(fs.chains)
	fs.shapes.clear()
	fs.layouts.clear()
	fs.configGen.Add(1)
	fs.gen.Add(1)
}

func (fs *FontSystem) invalidateAfterWebEvictLocked() {
	fs.shapes.clear()
	fs.layouts.clear()
	fs.gen.Add(1)
}

func detectColorFormat(ld *ot.Loader) ColorFormat {
	if ld.HasTable(tagCBDT) || ld.HasTable(tagSbix) {
		return ColorBitmap
	}
	if ld.HasTable(tagCOLR) && ld.HasTable(tagCPAL) {
		return ColorLayers
	}
	return NoColor
}

// fingerprintFontBytes digests length and three small byte windows (head/mid/tail)
// so large font deduplication buckets stay O(1) without hashing megabytes.
func fingerprintFontBytes(data []byte) [32]byte {
	h := sha256.New()
	var lenBuf [8]byte
	binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(data)))
	h.WriteBytes(lenBuf[:])
	if len(data) <= fpWindowBytes*3 {
		h.WriteBytes(data)
	} else {
		h.WriteBytes(data[:fpWindowBytes])
		mid := len(data)/2 - fpWindowBytes/2
		h.WriteBytes(data[mid : mid+fpWindowBytes])
		h.WriteBytes(data[len(data)-fpWindowBytes:])
	}
	return h.Sum256()
}

func fingerprintReaderAt(ra *io.SectionReader) (fp [32]byte, ok bool) {
	size := ra.Size()
	if size <= 0 {
		return fp, false
	}
	h := sha256.New()
	var lenBuf [8]byte
	binary.LittleEndian.PutUint64(lenBuf[:], uint64(size))
	h.WriteBytes(lenBuf[:])

	var scratch [fpWindowBytes * 3]byte
	if size <= fpWindowBytes*3 {
		n, readErr := readFullAt(ra, scratch[:int(size)], 0)
		if readErr != nil || int64(n) != size {
			return fp, false
		}
		h.WriteBytes(scratch[:n])
	} else {
		head := scratch[:fpWindowBytes]
		midBuf := scratch[fpWindowBytes : fpWindowBytes*2]
		tail := scratch[fpWindowBytes*2:]
		if n, err := readFullAt(ra, head, 0); err != nil || n != fpWindowBytes {
			return fp, false
		}
		midOff := size/2 - fpWindowBytes/2
		if n, err := readFullAt(ra, midBuf, midOff); err != nil || n != fpWindowBytes {
			return fp, false
		}
		if n, err := readFullAt(ra, tail, size-fpWindowBytes); err != nil || n != fpWindowBytes {
			return fp, false
		}
		h.WriteBytes(head)
		h.WriteBytes(midBuf)
		h.WriteBytes(tail)
	}
	return h.Sum256(), true
}

func sameFS(a, b iofs.FS) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Type() != vb.Type() {
		return false
	}
	if va.Comparable() && vb.Comparable() {
		return a == b
	}
	if va.Kind() == reflect.Map {
		return va.Pointer() == vb.Pointer()
	}
	return false
}

func readFullAt(ra io.ReaderAt, p []byte, off int64) (int, error) {
	total := 0
	for total < len(p) {
		n, err := ra.ReadAt(p[total:], off+int64(total))
		total += n
		if err != nil {
			if err == io.EOF && total == len(p) {
				return total, nil
			}
			return total, err
		}
		if n == 0 {
			return total, io.ErrUnexpectedEOF
		}
	}
	return total, nil
}

func (fs *FontSystem) sameBlobLocked(old, next *registeredBlob, res ot.Resource, lds []*ot.Loader) bool {
	if old.data != nil && next.data != nil {
		return bytes.Equal(old.data, next.data)
	}
	if a, b := old.source, next.source; a != nil && b != nil {
		if a.size != b.size || a.metadata != b.metadata {
			return false
		}
		if a.sameFile(b) {
			if a.modTime.Equal(b.modTime) {
				return true
			}
			if a.digest != nil && b.digest != nil && *a.digest == *b.digest {
				a.modTime = b.modTime
				return true
			}
			return false
		}
	}

	var srcModTime time.Time
	if old.source != nil {
		srcModTime = old.source.modTime
	}
	fs.mu.Unlock()
	defer fs.mu.Lock()
	if old.data != nil {
		return equalFontStreams(bytes.NewReader(old.data), res, int64(len(old.data)), next.source.size)
	}
	src := old.source
	size := int64(len(next.data))
	if next.source != nil {
		size = next.source.size
	} else if computeLoadersMetaDigest(lds) != src.metadata {
		return false
	}
	f, err := src.fsys.Open(src.path)
	if err != nil {
		return false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() != src.size || !fi.ModTime().Equal(srcModTime) {
		return false
	}
	return equalFontStreams(f, res, src.size, size)
}

func equalFontStreams(a io.Reader, b io.ReaderAt, sizeA, sizeB int64) bool {
	if sizeA != sizeB {
		return false
	}
	var x, y [32 * 1024]byte
	for off := int64(0); off < sizeA; {
		n := min(int64(len(x)), sizeA-off)
		if _, err := io.ReadFull(a, x[:n]); err != nil {
			return false
		}
		if _, err := readFullAt(b, y[:n], off); err != nil || !bytes.Equal(x[:n], y[:n]) {
			return false
		}
		off += n
	}
	return true
}

func computeLoadersMetaDigest(lds []*ot.Loader) [32]byte {
	h := sha256.New()
	var scratch [8]byte
	binary.LittleEndian.PutUint64(scratch[:], uint64(len(lds)))
	h.WriteBytes(scratch[:])

	metaTags := [5]ot.Tag{tagHead, tagName, tagOS2, tagFvar, tagCmap}
	var buf []byte
	for _, ld := range lds {
		binary.LittleEndian.PutUint32(scratch[:4], uint32(ld.Type))
		h.WriteBytes(scratch[:4])
		tablesList := ld.Tables()
		binary.LittleEndian.PutUint32(scratch[:4], uint32(len(tablesList)))
		h.WriteBytes(scratch[:4])
		for _, tg := range tablesList {
			binary.LittleEndian.PutUint32(scratch[:4], uint32(tg))
			h.WriteBytes(scratch[:4])
		}
		for _, tg := range metaTags {
			if !ld.HasTable(tg) {
				scratch[0] = 0
				h.WriteBytes(scratch[:1])
				continue
			}
			scratch[0] = 1
			h.WriteBytes(scratch[:1])
			if raw, err := ld.RawTableTo(tg, buf); err == nil {
				buf = raw
				binary.LittleEndian.PutUint64(scratch[:], uint64(len(raw)))
				h.WriteBytes(scratch[:])
				h.WriteBytes(raw)
			} else {
				scratch[0] = 0xff
				h.WriteBytes(scratch[:1])
			}
		}
	}
	return h.Sum256()
}
