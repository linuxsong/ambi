# Third-party notices

ambi includes code and data derived from the following third-party projects.

## Taffy

- Project: https://github.com/DioxusLabs/taffy
- Version: commit 0064bd54cbe38bf1d8bcd6ec6ab0704d45fb048a (crate version 0.15.1)
- Used in: `internal/layout` (a Go port of Taffy's flexbox, grid, leaf,
  out-of-flow positioning, rounding and cache code)
- License: MIT

```
MIT License

Copyright (c) 2018 Visly Inc.
Copyright (c) 2026 Taffy Authors

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## AccessKit

- Upstream project: https://github.com/AccessKit/accesskit-c
- Fork (Linux builds): https://github.com/linuxsong/accesskit-c (linking https://github.com/linuxsong/accesskit)
- Version:
  - Windows (`windows/amd64`, default) and macOS (`darwin/arm64`, optional fallback only): upstream `0.23.2` (commit `99023c87eca49531a8e1efc4657e35779257a463`, unmodified)
  - Linux (`linux/amd64`, `linux/arm64`, default): patched fork `0.23.2+ambi.1` (release tag `atspi-teardown-v1`, commit `fe956f2dcabca9adbe1f91f59d91f544` in `linuxsong/accesskit-c` linking commit `3edb2b23b85b0b5f82f7bab6144b62805cec7bd2` in `linuxsong/accesskit`)
- Used in: default desktop accessibility backend on Linux and Windows, loaded dynamically at runtime; macOS uses the built-in pure-Go `NSAccessibility` backend by default, and `darwin/arm64` AccessKit is retained only as an optional fallback installed explicitly via `cmd/ambi-dependencies install -target darwin-arm64 -components accesskit` and bundled explicitly via `cmd/ambi-bundle -accesskit <path>` (`cmd/ambi-dependencies` installs the per-target shared library alongside `LICENSE-MIT`, `LICENSE-APACHE`, and `LICENSE.chromium`, which `cmd/ambi-bundle` embeds in distributed packages when AccessKit is included).
- License: MIT or Apache-2.0 (`LICENSE-MIT` / `LICENSE-APACHE`), plus `LICENSE.chromium` for Chromium-derived tree/role concepts.

**Notice of Modifications (Apache-2.0 §4(b) — Linux Fork):**

Linux distributions ship binaries built from `linuxsong/accesskit-c` (`0.23.2+ambi.1`) rather than unmodified upstream `0.23.2`. The fork carries minimal lifecycle and reproducible packaging modifications based on `99023c87eca49531a8e1efc4657e35779257a463`:

- `linuxsong/accesskit@3edb2b23b85b0b5f82f7bab6144b62805cec7bd2` modified `adapters/unix/src/atspi/bus.rs`, `adapters/unix/src/atspi/object_id.rs`, and `adapters/unix/src/context.rs` to remove exported AT-SPI object subtrees when adapters close and ignore delayed registrations for adapters that have already closed, preventing D-Bus object and memory leaks across window close/recreate lifecycles.
- `linuxsong/accesskit-c@fe956f2dcabca9adbe1f91f59d91f544` updated `Cargo.toml`, `Cargo.lock`, `.github/scripts/package-linux.sh`, and `.github/workflows/publish-patched.yml` to pin the patched Unix adapter and build reproducible GNU `linux/amd64` and `linux/arm64` shared libraries.

**Upstream Convergence & Exit Path:**

The underlying Unix AT-SPI teardown defect is tracked upstream at `https://github.com/AccessKit/accesskit/issues/877` (`AccessKit/accesskit#877`). Once upstream releases an official `accesskit-c` artifact incorporating the AT-SPI object subtree teardown fix, ambi will switch Linux targets back to upstream `AccessKit/accesskit-c` by updating `internal/nativedeps` (release URLs, per-file SHA-256 digests, and pinned version metadata) and `internal/platform/accesskit/loader.go` (`pinnedVersion`), retiring the `linuxsong/accesskit-c` fork without changing public Go APIs.

### Windows MinGW Runtime Toolchain (`accesskit.dll`, `D4741`)

The pinned upstream Windows GNU build (`accesskit.dll`, `0.23.2`, `5,231,809` bytes, `lib/windows/x86_64/mingw/shared/accesskit.dll`) dynamically links `msvcrt.dll` and statically links:

- **GCC `libgcc` / `libgcc_eh` runtime support (`___chkstk_ms`, `_GCC_specific_handler`, `_Unwind_RaiseException`)**: Redistributed under **GPL-3.0-or-later WITH GCC-exception-3.1** (https://www.gnu.org/licenses/gcc-exception-3.1.html), permitting static linking and redistribution in binaries compiled with an Eligible Compilation Process without applying GPL copyleft to ambi or downstream applications.
- **MinGW-w64 CRT & TLS startup runtime (`Mingw-w64 runtime failure`)**: Licensed under **ZPL-2.1** and MinGW-w64 public-domain / permissive terms (https://opensource.org/license/zpl-2-1; https://sourceforge.net/p/mingw-w64/mingw-w64/ci/master/tree/COPYING).

```
MinGW-w64 runtime (ZPL-2.1 — https://opensource.org/license/zpl-2-1):
Zope Public License (ZPL) Version 2.1

Copyright (c) 2009 - 2013 by the mingw-w64 project

A copyright notice accompanies this license document that identifies the
copyright holders.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

1. Redistributions in source code must retain the accompanying copyright
   notice, this list of conditions, and the following disclaimer.
2. Redistributions in binary form must reproduce the accompanying
   copyright notice, this list of conditions, and the following disclaimer
   in the documentation and/or other materials provided with the distribution.
3. Names of the copyright holders must not be used to endorse or promote
   products derived from this software without prior written permission from
   the copyright holders.
4. The right to distribute this software or to use it for any purpose does
   not give you the right to use Servicemarks (sm) or Trademarks (tm) of the
   copyright holders. Use of them is covered by separate agreement with the
   copyright holders.
5. If any files are modified, you must cause the modified files to carry
   prominent notices stating that you changed the files and the date of any
   change.

Disclaimer: THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS ``AS IS'' AND ANY
EXPRESSED OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED
WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDERS BE LIABLE FOR ANY DIRECT,
INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING,
BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY THEORY OF
LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT (INCLUDING NEGLIGENCE
OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF THIS SOFTWARE, EVEN IF
ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

## d3

- Project: https://github.com/d3
- License: ISC

`chart/internal/scale` and `chart/internal/shape` are Go ports of parts of
the following d3 modules. All are by Mike Bostock under the ISC license:

| Module | Version | Copyright | Used in |
| --- | --- | --- | --- |
| d3-array | 3.2.4 | 2010-2023 Mike Bostock | `scale`: ticks, tickIncrement, tickStep, bisector |
| d3-scale | 4.0.2 | 2010-2021 Mike Bostock | `scale`: linear, time, band, nice |
| d3-time | 3.1.0 | 2010-2022 Mike Bostock | `scale`: time intervals and tick intervals |
| d3-shape | 3.2.0 | 2010-2022 Mike Bostock | `shape`: line, area, curves, pie, arc |
| d3-path | 3.1.0 | 2015-2022 Mike Bostock | `shape`: arc path construction |

```
Copyright 2010-2023 Mike Bostock

Permission to use, copy, modify, and/or distribute this software for any purpose
with or without fee is hereby granted, provided that the above copyright notice
and this permission notice appear in all copies.

THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES WITH
REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF MERCHANTABILITY AND
FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR ANY SPECIAL, DIRECT,
INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES WHATSOEVER RESULTING FROM LOSS
OF USE, DATA OR PROFITS, WHETHER IN AN ACTION OF CONTRACT, NEGLIGENCE OR OTHER
TORTIOUS ACTION, ARISING OUT OF OR IN CONNECTION WITH THE USE OR PERFORMANCE OF
THIS SOFTWARE.
```

## Lucide

- Project: https://github.com/lucide-icons/lucide
- Version: 1.87.0 (tag `1.87.0`, commit 63ca41480af7e4a76d8d3484b9f61fcf96d90f9a)
- Used in: built-in icon shapes. `internal/gen/icongen` converts the SVG files
  in `internal/gen/icongen/lucide/` into `internal/text/icons_gen.go` and
  `ui/icon_gen.go`.
- License: ISC; the icons derived from Feather, listed in the license below,
  are also under the MIT license.

```
ISC License

Copyright (c) 2026 Lucide Icons and Contributors

Permission to use, copy, modify, and/or distribute this software for any
purpose with or without fee is hereby granted, provided that the above
copyright notice and this permission notice appear in all copies.

THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES
WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR
ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN AN
ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT OF
OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.

---

The following Lucide icons are derived from the Feather project:

airplay, alert-circle, alert-octagon, alert-triangle, aperture, arrow-down-circle, arrow-down-left, arrow-down-right, arrow-down, arrow-left-circle, arrow-left, arrow-right-circle, arrow-right, arrow-up-circle, arrow-up-left, arrow-up-right, arrow-up, at-sign, calendar, cast, check, chevron-down, chevron-left, chevron-right, chevron-up, chevrons-down, chevrons-left, chevrons-right, chevrons-up, circle, clipboard, clock, code, columns, command, compass, corner-down-left, corner-down-right, corner-left-down, corner-left-up, corner-right-down, corner-right-up, corner-up-left, corner-up-right, crosshair, database, divide-circle, divide-square, dollar-sign, download, external-link, feather, frown, hash, headphones, help-circle, info, italic, key, layout, life-buoy, link-2, link, loader, lock, log-in, log-out, maximize, meh, minimize, minimize-2, minus-circle, minus-square, minus, monitor, moon, more-horizontal, more-vertical, move, music, navigation-2, navigation, octagon, pause-circle, percent, plus-circle, plus-square, plus, power, radio, rss, search, server, share, shopping-bag, sidebar, smartphone, smile, square, table-2, tablet, target, terminal, trash-2, trash, triangle, tv, type, upload, x-circle, x-octagon, x-square, x, zoom-in, zoom-out

The MIT License (MIT) (for the icons listed above)

Copyright (c) 2013-present Cole Bemis

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## Unicode CLDR

The language direction tables in `internal/text/locale_direction_gen.go`
are derived from CLDR 49 `likelySubtags.xml`, `scriptMetadata.txt`, and
`supplementalMetadata.xml`. The date controls' regional tables in
`internal/cldr` and `internal/localedata` are derived from CLDR 49 date and supplemental data, using
CLDR coverage levels to select the locales.

```
UNICODE LICENSE V3

COPYRIGHT AND PERMISSION NOTICE

Copyright © 1991-2026 Unicode, Inc. (CLDR data)
Copyright © 2015-2024 Unicode, Inc. (CLDR JSON)

NOTICE TO USER: Carefully read the following legal agreement. BY
DOWNLOADING, INSTALLING, COPYING OR OTHERWISE USING DATA FILES, AND/OR
SOFTWARE, YOU UNEQUIVOCALLY ACCEPT, AND AGREE TO BE BOUND BY, ALL OF THE
TERMS AND CONDITIONS OF THIS AGREEMENT. IF YOU DO NOT AGREE, DO NOT
DOWNLOAD, INSTALL, COPY, DISTRIBUTE OR USE THE DATA FILES OR SOFTWARE.

Permission is hereby granted, free of charge, to any person obtaining a
copy of data files and any associated documentation (the "Data Files") or
software and any associated documentation (the "Software") to deal in the
Data Files or Software without restriction, including without limitation
the rights to use, copy, modify, merge, publish, distribute, and/or sell
copies of the Data Files or Software, and to permit persons to whom the
Data Files or Software are furnished to do so, provided that either (a)
this copyright and permission notice appear with all copies of the Data
Files or Software, or (b) this copyright and permission notice appear in
associated Documentation.

THE DATA FILES AND SOFTWARE ARE PROVIDED "AS IS", WITHOUT WARRANTY OF ANY
KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF
MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT OF
THIRD PARTY RIGHTS.

IN NO EVENT SHALL THE COPYRIGHT HOLDER OR HOLDERS INCLUDED IN THIS NOTICE
BE LIABLE FOR ANY CLAIM, OR ANY SPECIAL INDIRECT OR CONSEQUENTIAL DAMAGES,
OR ANY DAMAGES WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS,
WHETHER IN AN ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION,
ARISING OUT OF OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THE DATA
FILES OR SOFTWARE.

Except as contained in this notice, the name of a copyright holder shall
not be used in advertising or otherwise to promote the sale, use or other
dealings in these Data Files or Software without prior written
authorization of the copyright holder.

SPDX-License-Identifier: Unicode-3.0
```

## wgpu-native

- Project: https://github.com/gfx-rs/wgpu-native
- Version: `v29.0.1.1`
- Used in: GPU rendering backend across macOS (`libwgpu_native.dylib`), Linux (`libwgpu_native.so`), and Windows (`wgpu_native.dll`), loaded via `purego` and redistributed by `cmd/ambi-bundle`.
- Base License: `MIT OR Apache-2.0` (full `LICENSE.MIT` and `LICENSE.APACHE` texts are installed by `cmd/ambi-dependencies` and embedded verbatim in `THIRD-PARTY-NOTICES.txt` by `cmd/ambi-bundle`).

### Static Dependencies & Runtime Toolchain Audit (`D1323`, Windows `wgpu_native.dll`)

For the distributed Windows GNU build (`wgpu_native.dll`, `13,919,443` bytes, `x86_64-pc-windows-gnu`, `v29.0.1.1` features `wgsl,spirv,glsl,dx12,metal,vulkan,gles`), binary inspection (`objdump -p` / symbol scan) and resolved `Cargo.lock` dependency graph auditing establish the following statically linked components:

1. **Compiler / C Runtime Toolchain (`x86_64-pc-windows-gnu`):**
   - **GCC `libgcc` / `libgcc_eh` (`___chkstk_ms`, `_GCC_specific_handler`, `_Unwind_RaiseException`)**: Redistributed under **GPL-3.0-or-later WITH GCC-exception-3.1** (GCC Runtime Library Exception v3.1, https://www.gnu.org/licenses/gcc-exception-3.1.html), permitting static linking and redistribution in binaries compiled with an Eligible Compilation Process without applying GPL copyleft to ambi or downstream applications.
   - **MinGW-w64 CRT & TLS startup runtime (`___w64_mingwthr_add_key_dtor`, `__mingw_TLScallback`)**: Licensed under **ZPL-2.1** and MinGW-w64 public-domain / permissive terms (`https://sourceforge.net/p/mingw-w64/mingw-w64/ci/master/tree/COPYING`). `wgpu_native.dll` dynamically imports Windows system DLLs and UCRT (`api-ms-win-crt-*-l1-1-0.dll`, `KERNEL32.dll`, `user32.dll`, `gdi32.dll`, `opengl32.dll`, `combase.dll`, etc.), and does not depend on `msvcrt.dll` or `libgcc_s_seh-1.dll`.
   - **`winpthreads` verification**: PE import and symbol inspection of `wgpu_native.dll` (`v29.0.1.1`) confirms that neither `libwinpthread-1.dll` is imported nor `winpthreads` (`pthread_*`) symbols are statically linked (Rust `std` targets Win32 synchronization primitives on `x86_64-pc-windows-gnu`). Future `wgpu-native` updates must re-run this audit under ADR-055 §9.
   - **Rust Standard Library (`panic_unwind` / backtrace) crates linked in DLL**: `addr2line 0.25.0`, `gimli 0.32.0`, `memchr 2.7.5` (`Unlicense OR MIT`), `object 0.37.3`, `rustc-demangle 0.1.26` (`MIT OR Apache-2.0`).

2. **Resolved Windows GNU Runtime Rust Crates (`66` crates; excluding build-host `proc-macro` / `build-dependencies`):**

| Crate | Version | License | Copyright / Notice |
| --- | --- | --- | --- |
| `pp-rs` | `0.2.1` | `BSD-3-Clause` | Copyright (c) 2020, Corentin Wallez |
| `zerocopy` | `0.8.52` | `BSD-2-Clause OR Apache-2.0 OR MIT` | Copyright 2019, 2023 The Fuchsia Authors |
| `libloading` | `0.8.9` | `ISC` | Copyright © 2015, Simonas Kazlauskas |
| `foldhash` | `0.1.5`, `0.2.0` | `Zlib` | Copyright (c) 2024 Orson Peters |
| `bytemuck` | `1.25.0` | `Zlib OR Apache-2.0 OR MIT` | Copyright (c) 2019 Daniel "Lokathor" Gee |
| `glow` | `0.17.0` | `MIT OR Apache-2.0 OR Zlib` | Joshua Groves, Dzmitry Malyshau |
| `raw-window-handle` | `0.6.2` | `MIT OR Apache-2.0 OR Zlib` | Copyright (c) 2019-2020 Osspial |
| `unicode-ident` | `1.0.24` | `(MIT OR Apache-2.0) AND Unicode-3.0` | Copyright © 1991-2023 Unicode, Inc. (see Unicode License v3 above) |
| `libm` | `0.2.16` | `MIT` | Copyright (c) 2018 Jorge Aparicio; includes musl/Sun/Arm/CORE-MATH notices below |
| `unicode-width` | `0.2.2` | `MIT OR Apache-2.0` | Copyright (c) 2015 The Rust Project Developers |
| `unicode-xid` | `0.2.6` | `MIT OR Apache-2.0` | Copyright (c) 2015 The Rust Project Developers |
| `codespan-reporting` | `0.13.1` | `Apache-2.0` | Brendan Zabarauskas (`wgpu-native` embeds `LICENSE.APACHE`) |
| `glutin_wgl_sys` | `0.6.1` | `Apache-2.0` | Kirill Chibisov |
| `spirv` | `0.4.0+sdk-1.4.341.0` | `Apache-2.0` | Lei Zhang / Khronos (`gfx-rs/rspirv`) |
| `hexf-parse` | `0.2.1` | `CC0-1.0` | Kang Seonghoon |
| `ordered-float` | `5.3.0` | `MIT` | Copyright (c) 2015 Jonathan Reem |

Additional `49` statically linked runtime Rust crates dual-licensed under `MIT OR Apache-2.0` (with copyright notices preserved): `allocator-api2 0.2.21`, `arrayvec 0.7.7` (Ulrik Sverdrup "bluss" 2015-2023), `ash 0.38.0+1.3.281` (Copyright (c) 2016 ASH / Maik Klein), `bit-set 0.9.1` (The Rust Project Developers), `bit-vec 0.9.1` (The Rust Project Developers), `bitflags 2.13.0` (Copyright (c) 2014 The Rust Project Developers), `cfg-if 1.0.4` (Copyright (c) 2014 Alex Crichton), `equivalent 1.0.2`, `fixedbitset 0.5.7`, `gpu-allocator 0.28.0` (Copyright (c) 2021 Traverse Research B.V.), `gpu-descriptor 0.3.2`, `gpu-descriptor-types 0.2.0`, `half 2.7.1`, `hashbrown 0.15.5`, `hashbrown 0.16.1`, `hashbrown 0.17.1` (Copyright (c) 2016 Amanieu d'Antras), `indexmap 2.14.0`, `khronos-egl 6.0.0`, `libc 0.2.186` (Copyright (c) The Rust Project Developers), `lock_api 0.4.14` (Copyright (c) 2016 The Rust Project Developers), `log 0.4.33` (Copyright (c) 2014 The Rust Project Developers), `naga 29.0.3` (Copyright (c) 2025 The gfx-rs developers), `num-traits 0.2.19` (Copyright (c) 2014 The Rust Project Developers), `once_cell 1.21.4`, `parking_lot 0.12.5` (Copyright (c) 2016 The Rust Project Developers), `parking_lot_core 0.9.12` (Copyright (c) 2016 The Rust Project Developers), `petgraph 0.8.3`, `presser 0.3.1`, `profiling 1.0.18`, `range-alloc 0.1.5` (Copyright (c) 2023 The gfx-rs developers), `renderdoc-sys 1.1.0` (Copyright (c) 2022 Eyal Kalderon), `rustc-hash 1.1.0`, `scopeguard 1.2.0` (Copyright (c) 2016-2019 Ulrik Sverdrup "bluss" and scopeguard developers), `smallvec 1.15.2` (Copyright (c) 2018 The Servo Project Developers), `thiserror 2.0.18`, `wgpu-core 29.0.3`, `wgpu-core-deps-windows-linux-android 29.0.3`, `wgpu-hal 29.0.3`, `wgpu-naga-bridge 29.0.3`, `wgpu-types 29.0.3` (Copyright (c) 2025 The gfx-rs developers), `windows 0.62.2`, `windows-collections 0.3.2`, `windows-core 0.62.2`, `windows-future 0.3.2`, `windows-link 0.2.1`, `windows-numerics 0.3.1`, `windows-result 0.4.1`, `windows-strings 0.5.1`, `windows-threading 0.2.1` (Copyright (c) Microsoft Corporation).

*(On macOS and Linux, `wgpu-native` uses the same core workspace under `MIT OR Apache-2.0`, substituting platform-specific bindings such as `objc2*` / `block2` / `dispatch2` [MIT or Zlib] on macOS and `wayland-sys` / `dlib` [MIT] / `slotmap` [Zlib] on Linux.)*

```
pp-rs 0.2.1 (BSD-3-Clause):
Copyright (c) 2020, Corentin Wallez
All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

1. Redistributions of source code must retain the above copyright notice, this
   list of conditions and the following disclaimer.
2. Redistributions in binary form must reproduce the above copyright notice,
   this list of conditions and the following disclaimer in the documentation
   and/or other materials provided with the distribution.
3. Neither the name of the copyright holder nor the names of its
   contributors may be used to endorse or promote products derived from
   this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE
FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL
DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR
SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER
CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY,
OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

```
zerocopy 0.8.52 (BSD-2-Clause):
Copyright 2019 The Fuchsia Authors.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

```
libloading 0.8.9 (ISC):
Copyright © 2015, Simonas Kazlauskas

Permission to use, copy, modify, and/or distribute this software for any purpose with or without
fee is hereby granted, provided that the above copyright notice and this permission notice appear
in all copies.

THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES WITH REGARD TO THIS
SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE
AUTHOR BE LIABLE FOR ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN AN ACTION OF CONTRACT,
NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT OF OR IN CONNECTION WITH THE USE OR PERFORMANCE OF
THIS SOFTWARE.
```

```
foldhash 0.1.5 / 0.2.0 (Zlib):
Copyright (c) 2024 Orson Peters

This software is provided 'as-is', without any express or implied warranty. In
no event will the authors be held liable for any damages arising from the use of
this software.

Permission is granted to anyone to use this software for any purpose, including
commercial applications, and to alter it and redistribute it freely, subject to
the following restrictions:

1. The origin of this software must not be misrepresented; you must not claim
   that you wrote the original software. If you use this software in a product,
   an acknowledgment in the product documentation would be appreciated but is
   not required.
2. Altered source versions must be plainly marked as such, and must not be
   misrepresented as being the original software.
3. This notice may not be removed or altered from any source distribution.
```

```
bytemuck 1.25.0 / glow 0.17.0 / raw-window-handle 0.6.2 (Zlib):
Copyright (c) 2019 Daniel "Lokathor" Gee (bytemuck)
Copyright (c) 2019-2020 Osspial (raw-window-handle)

This software is provided 'as-is', without any express or implied warranty. In
no event will the authors be held liable for any damages arising from the use of
this software.

Permission is granted to anyone to use this software for any purpose, including
commercial applications, and to alter it and redistribute it freely, subject to
the following restrictions:

1. The origin of this software must not be misrepresented; you must not claim
   that you wrote the original software. If you use this software in a product,
   an acknowledgment in the product documentation would be appreciated but is
   not required.
2. Altered source versions must be plainly marked as such, and must not be
   misrepresented as being the original software.
3. This notice may not be removed or altered from any source distribution.
```

```
libm 0.2.16 (MIT — derived math attributions):
Copyright (c) 2018 Jorge Aparicio

Portions of this software are derived from third-party works licensed under
terms compatible with the MIT license:
* musl libc (https://www.musl-libc.org/): Copyright © 2005-2020 Rich Felker, et al.
* The CORE-MATH project (https://core-math.gitlabpages.inria.fr/): MIT license
* Math portions (src/math/* and src/complex/*):
  Copyright © 1993,2004 Sun Microsystems or
  Copyright © 2003-2011 David Schultz or
  Copyright © 2003-2009 Steven G. Kargl or
  Copyright © 2003-2009 Bruce D. Evans or
  Copyright © 2008 Stephen L. Moshier or
  Copyright © 2017-2018 Arm Limited
```

```
MinGW-w64 runtime (ZPL-2.1 — https://opensource.org/license/zpl-2-1):
Zope Public License (ZPL) Version 2.1

Copyright (c) 2009 - 2013 by the mingw-w64 project

A copyright notice accompanies this license document that identifies the
copyright holders.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

1. Redistributions in source code must retain the accompanying copyright
   notice, this list of conditions, and the following disclaimer.
2. Redistributions in binary form must reproduce the accompanying
   copyright notice, this list of conditions, and the following disclaimer
   in the documentation and/or other materials provided with the distribution.
3. Names of the copyright holders must not be used to endorse or promote
   products derived from this software without prior written permission from
   the copyright holders.
4. The right to distribute this software or to use it for any purpose does
   not give you the right to use Servicemarks (sm) or Trademarks (tm) of the
   copyright holders. Use of them is covered by separate agreement with the
   copyright holders.
5. If any files are modified, you must cause the modified files to carry
   prominent notices stating that you changed the files and the date of any
   change.

Disclaimer: THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS ``AS IS'' AND ANY
EXPRESSED OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED
WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDERS BE LIABLE FOR ANY DIRECT,
INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING,
BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY THEORY OF
LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT (INCLUDING NEGLIGENCE
OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF THIS SOFTWARE, EVEN IF
ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

## Test-only material

The bundle command includes the notices above. The following data is shipped only in the source tree.

- `internal/layout/testdata/flex_fixtures.json` and `internal/layout/testdata/grid_fixtures.json` are converted from Taffy's `tests/xml/flex` and `tests/xml/grid` fixtures.
- `chart/internal/testdata/*.json` is generated by the d3 modules above (`chart/internal/testdata/gen/gen.mjs`).

### Noto Sans Arabic and Noto Sans Hebrew (test fonts)

- Project: https://github.com/notofonts/arabic and https://github.com/notofonts/hebrew
- Version: Noto Sans Arabic 2.013, Noto Sans Hebrew 3.001
- Used in: `internal/text/testdata/NotoSansArabic-subset.ttf` and
  `internal/text/testdata/NotoSansHebrew-subset.ttf`, subsets of the regular
  weights used only by tests (bidirectional text, ADR-018); they are not
  embedded in ambi builds
- License: SIL Open Font License 1.1, full text in
  `internal/text/testdata/OFL.txt`

```
Copyright 2022 The Noto Project Authors (https://github.com/notofonts/arabic)
Copyright 2024 The Noto Project Authors (https://github.com/notofonts/hebrew)
```

### Unicode Character Database (test data)

- Project: https://www.unicode.org/Public/17.0.0/ucd/
- Version: `BidiCharacterTest-17.0.0.txt` (2025-07-30)
- Used in: `internal/text/testdata/BidiCharacterTest-subset.txt`, every 100th
  test case of the file, used only by tests; the file keeps the original
  header
- License: Unicode License v3 and terms of use,
  https://www.unicode.org/terms_of_use.html

```
© 2025 Unicode®, Inc.
Unicode and the Unicode Logo are registered trademarks of Unicode, Inc. in
the U.S. and other countries.
```
