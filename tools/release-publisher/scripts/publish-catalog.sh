#!/usr/bin/env bash
set -euo pipefail

: "${CONTENT_BUCKET:?CONTENT_BUCKET is required}"
: "${CLOUDFRONT_DISTRIBUTION_ID:?CLOUDFRONT_DISTRIBUTION_ID is required}"
: "${RELEASE_ORIGIN:=https://releases.intrusive.ai}"

entry="${1:?usage: publish-catalog.sh ENTRY_JSON [PRODUCT] [NOTES_FILE] [GATEWAY_COMPATIBILITY_FILE] [GATEWAY_SAMPLE_FILE]}"
product="${2:-attack_harness}"
case "$product" in
  operator_sandbox|attack_harness|interceptor_sandbox) ;;
  *) echo "unsupported catalog product: $product" >&2; exit 1 ;;
esac
key="docs/releases/$product.json"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
# Snapshot each file so the bytes hashed by prepare are the bytes uploaded.
prepare_args=(--product "$product" --entry "$entry" --output "$work/entry.json")
if [[ -n "${3:-}" ]]; then
  cp "$3" "$work/notes.txt"
  prepare_args+=(--notes "$work/notes.txt")
fi
if [[ -n "${4:-}" ]]; then
  cp "$4" "$work/gateway-compatibility.json"
  prepare_args+=(--gateway-compatibility "$work/gateway-compatibility.json")
fi
if [[ -n "${5:-}" ]]; then
  cp "$5" "$work/gateway-sample.json"
  prepare_args+=(--gateway-sample "$work/gateway-sample.json")
fi
go run ./cmd/catalog-publisher catalog prepare "${prepare_args[@]}"
entry="$work/entry.json"

# publish_immutable NAME FILE URL CONTENT_TYPE
# Creates a content-addressed object once, then verifies S3 and public bytes.
# An existing object counts only if its bytes and headers match exactly.
publish_immutable() {
  local name="$1" file="$2" url="$3" content_type="$4"
  local key="${url#/}" written=false attempt
  for attempt in 1 2 3 4 5; do
    if aws s3api put-object --bucket "$CONTENT_BUCKET" --key "$key" \
      --body "$file" --content-type "$content_type" \
      --cache-control 'public,max-age=31536000,immutable' --checksum-algorithm SHA256 \
      --if-none-match '*' > "$work/upload-result.json" 2> "$work/upload-error.txt"; then
      jq -e '.ChecksumSHA256 and .VersionId' "$work/upload-result.json" >/dev/null
      written=true
      break
    fi
    if grep -q 'PreconditionFailed' "$work/upload-error.txt"; then
      written=true # An identical-byte retry is checked by the readback below.
      break
    fi
    if ! grep -q 'ConditionalRequestConflict' "$work/upload-error.txt"; then
      cat "$work/upload-error.txt" >&2
      exit 1
    fi
  done
  [[ "$written" == true ]] || { echo "$name upload conflicted during all five attempts" >&2; exit 1; }
  aws s3api get-object --bucket "$CONTENT_BUCKET" --key "$key" "$work/upload-readback" > "$work/upload-head.json"
  cmp "$file" "$work/upload-readback" || { echo "$name in S3 differs from the submitted file: $url" >&2; exit 1; }
  jq -e --arg type "$content_type" '.ContentType == $type and .CacheControl == "public,max-age=31536000,immutable" and (.ContentEncoding == null) and (.ContentDisposition == null)' "$work/upload-head.json" >/dev/null \
    || { echo "$name in S3 has unexpected headers: $url" >&2; exit 1; }
  aws cloudfront create-invalidation --distribution-id "$CLOUDFRONT_DISTRIBUTION_ID" --paths "$url" >/dev/null
  curl --fail --silent --show-error --max-time 20 --max-redirs 0 \
    --header 'Cache-Control: no-cache' --output "$work/upload-public" "${RELEASE_ORIGIN%/}$url"
  cmp "$file" "$work/upload-public" || { echo "$name served publicly differs from the submitted file: $url" >&2; exit 1; }
}

# Publish files first so a visible catalog entry never points to an unverified upload.
if [[ -f "$work/notes.txt" ]]; then
  notes_url="$(jq -er '.release_notes.url' "$entry")"
  publish_immutable 'release notes' "$work/notes.txt" "$notes_url" 'text/plain; charset=utf-8'
fi
if [[ -f "$work/gateway-compatibility.json" ]]; then
  gateway_url="$(jq -er '.gateway_compatibility.url' "$entry")"
  publish_immutable 'gateway compatibility file' "$work/gateway-compatibility.json" "$gateway_url" 'application/json'
fi
if [[ -f "$work/gateway-sample.json" ]]; then
  sample_url="$(jq -er '.gateway_sample.url' "$entry")"
  publish_immutable 'gateway sample' "$work/gateway-sample.json" "$sample_url" 'application/json'
fi

published=false
for attempt in 1 2 3 4 5; do
  # Listing the exact key also distinguishes an absent catalog from access errors.
  aws s3api list-objects-v2 --bucket "$CONTENT_BUCKET" --prefix "$key" > "$work/list.json"
  current_exists=false
  merge_args=(--product "$product" --entry "$entry" --output "$work/next.json")
  condition=(--if-none-match '*')
  if jq -e --arg key "$key" 'any(.Contents[]?; .Key == $key)' "$work/list.json" >/dev/null; then
    aws s3api get-object --bucket "$CONTENT_BUCKET" --key "$key" "$work/current.json" > "$work/current-head.json"
    condition=(--if-match "$(jq -er '.ETag' "$work/current-head.json")")
    current_exists=true
    merge_args+=(--current "$work/current.json")
  fi
  go run ./cmd/catalog-publisher catalog merge "${merge_args[@]}"
  if [[ "$current_exists" == true ]] && cmp -s "$work/current.json" "$work/next.json"; then
    published=true
    break
  fi
  if aws s3api put-object --bucket "$CONTENT_BUCKET" --key "$key" \
    --body "$work/next.json" --content-type application/json \
    --cache-control 'public,max-age=0,must-revalidate' --checksum-algorithm SHA256 \
    "${condition[@]}" > "$work/result.json" 2> "$work/error.txt"; then
    jq -e '.ChecksumSHA256 and .VersionId' "$work/result.json" >/dev/null
    published=true
    break
  fi
  if ! grep -Eq 'PreconditionFailed|ConditionalRequestConflict' "$work/error.txt"; then
    cat "$work/error.txt" >&2
    exit 1
  fi
  # Another writer won. Re-read and re-merge rather than replacing its changes.
done
if [[ "$published" != true ]]; then
  echo 'catalog changed during all five attempts; retry publication from the product pipeline' >&2
  exit 1
fi

aws s3api get-object --bucket "$CONTENT_BUCKET" --key "$key" "$work/readback.json" > "$work/readback-head.json"
cmp "$work/next.json" "$work/readback.json"
jq -e '.ContentType == "application/json" and .CacheControl == "public,max-age=0,must-revalidate" and (.ContentEncoding == null)' "$work/readback-head.json" >/dev/null
aws cloudfront create-invalidation --distribution-id "$CLOUDFRONT_DISTRIBUTION_ID" --paths "/$key" >/dev/null
curl --fail --silent --show-error --max-time 20 --max-redirs 0 \
  --header 'Cache-Control: no-cache' --output "$work/public.json" "${RELEASE_ORIGIN%/}/$key"
cmp "$work/next.json" "$work/public.json"
printf 'published %s\n' "${RELEASE_ORIGIN%/}/$key"
