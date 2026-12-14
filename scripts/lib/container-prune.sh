# Shared Docker image retention helpers for scripts/linux/*.

ambi_is_managed_image_ref() {
	local repo=$1
	local keep_ref=$2
	if [[ -z $repo || -z $keep_ref ]]; then
		return 1
	fi
	case "$repo" in
		*crbot-*) return 1 ;;
		ambi-*) ;;
		*) return 1 ;;
	esac
	case "$keep_ref" in
		"$repo":*) ;;
		*) return 1 ;;
	esac
	return 0
}

# ambi_select_stale_repo_images <repo> <keep_ref> <images_table> <used_refs>
# Filters newline-separated "<repository>:<tag>\t<image_id>" rows in <images_table>
# and prints stale "<repository>:<tag>" references belonging to <repo> that may
# be safely removed after building <keep_ref>:
#   - enforces repo starts with ambi- (never crbot-*) and keep_ref matches <repo>:*
#   - only selects the 64-hex digest tags container-test.sh builds, so manual
#     tags such as :dev or :latest are never removed
#   - keeps <keep_ref>, ignores malformed/empty ID rows, other repos, and <none>
#   - skips any tag or image ID referenced by <used_refs> (running/existing containers)
ambi_select_stale_repo_images() {
	local repo=$1
	local keep_ref=$2
	local images_table=$3
	local used_refs=$4

	if ! ambi_is_managed_image_ref "$repo" "$keep_ref"; then
		return 0
	fi

	AMBI_PRUNE_USED="$used_refs" awk -F'\t' -v repo="$repo" -v keep_ref="$keep_ref" '
		BEGIN {
			used_raw = ENVIRON["AMBI_PRUNE_USED"]
			n = split(used_raw, lines, /\r?\n/)
			for (i = 1; i <= n; i++) {
				u = lines[i]
				gsub(/^[[:space:]]+|[[:space:]]+$/, "", u)
				if (u == "") {
					continue
				}
				used[u] = 1
				# Strip sha256: prefix so short/full IDs match consistently.
				if (index(u, "sha256:") == 1) {
					used[substr(u, 8)] = 1
					used[substr(u, 8, 12)] = 1
				}
			}
		}
		{
			ref = $1
			id = $2
			gsub(/^[[:space:]]+|[[:space:]]+$/, "", ref)
			gsub(/^[[:space:]]+|[[:space:]]+$/, "", id)
			if (ref == "" || id == "" || ref == keep_ref) {
				next
			}
			# Split at the last colon to extract repository and tag cleanly.
			colon = 0
			for (i = length(ref); i >= 1; i--) {
				if (substr(ref, i, 1) == ":") {
					colon = i
					break
				}
			}
			if (colon == 0) {
				next
			}
			r = substr(ref, 1, colon - 1)
			t = substr(ref, colon + 1)
			if (r != repo || t == "" || t == "<none>" || index(r, "crbot-") > 0 || index(t, "crbot-") > 0) {
				next
			}
			if (length(t) != 64 || t !~ /^[0-9a-f]+$/) {
				next
			}
			if (ref in used) {
				next
			}
			norm_id = id
			if (index(norm_id, "sha256:") == 1) {
				norm_id = substr(norm_id, 8)
			}
			if (id in used || norm_id in used || substr(norm_id, 1, 12) in used) {
				next
			}
			# Guard against docker ps returning full sha256 ID while image ls shows 12-char short ID.
			if (norm_id != "") {
				for (u in used) {
					if (length(u) >= 12 && (index(u, norm_id) == 1 || index(norm_id, u) == 1)) {
						next
					}
				}
			}
			print ref
		}
	' <<<"$images_table"
}

# ambi_prune_stale_repo_images <repo> <keep_ref>
# Removes old digest tags under <repo> that are no longer used by any container.
# Fails safe (exits 0 without removing anything) if Docker inventory commands fail.
# Uses plain `docker rmi` (never -f): Docker refuses to remove an image that a
# container created after the inventory snapshot still uses.
ambi_prune_stale_repo_images() {
	local repo=$1
	local keep_ref=$2

	if ! ambi_is_managed_image_ref "$repo" "$keep_ref"; then
		return 0
	fi
	local images_table
	if ! images_table=$(docker image ls --format '{{.Repository}}:{{.Tag}}	{{.ID}}' "$repo" 2>/dev/null); then
		return 0
	fi
	if [[ -z $images_table ]]; then
		return 0
	fi

	local used_refs ps_ids inspected
	if ! used_refs=$(docker ps -a --format '{{.Image}}' 2>/dev/null); then
		return 0
	fi
	if ! ps_ids=$(docker ps -a -q 2>/dev/null); then
		return 0
	fi
	if [[ -n $ps_ids ]]; then
		if ! inspected=$(docker inspect --format '{{.Image}}' $ps_ids 2>/dev/null) || [[ -z $inspected ]]; then
			return 0
		fi
		used_refs="$used_refs"$'\n'"$inspected"
	fi

	local stale ref
	stale=$(ambi_select_stale_repo_images "$repo" "$keep_ref" "$images_table" "$used_refs")
	while IFS= read -r ref; do
		[[ -n $ref ]] || continue
		case "$ref" in
			"$repo":*) ;;
			*) continue ;;
		esac
		case "$ref" in
			*crbot-*) continue ;;
		esac
		docker rmi "$ref" >/dev/null 2>&1 || true
	done <<<"$stale"
}
