#!/usr/bin/env bash
# Upload TIFF files to the georef IIIF server using multipart upload.
# Large files are split into 200 MB chunks to avoid proxy body size limits.
#
# Usage:
#   HOST=https://georef.example.com TOKEN=<api-token> bash scripts/upload_tiffs.sh <directory>
#
# HOST and TOKEN are required. TOKEN is the API_TOKEN set on the server.
# <directory> is the folder containing .tif / .tiff files (default: current directory).

set -euo pipefail

: "${HOST:?HOST is required (e.g. https://georef.example.com)}"
: "${TOKEN:?TOKEN is required (API_TOKEN value from the server)}"

SCAN_DIR="${1:-.}"
CHUNK_SIZE=209715200  # 200 MB per part
WORK_DIR="$(mktemp -d)"
trap 'rm -rf "$WORK_DIR"' EXIT

derive_title() {
    local fileName
    fileName="$(basename "$1")"
    echo "${fileName%.*}" | tr '_-' '  ' | sed 's/  */ /g;s/^ //;s/ $//'
}

upload_file() {
    local filePath="$1"
    local fileName
    fileName="$(basename "$filePath")"
    local title
    title="$(derive_title "$filePath")"
    local fileDir="$WORK_DIR/$fileName"
    mkdir -p "$fileDir"

    echo "Uploading: $fileName → \"$title\""

    # Split into chunks.
    split -b "$CHUNK_SIZE" "$filePath" "$fileDir/part_"
    local parts=("$fileDir"/part_*)
    local totalParts="${#parts[@]}"

    echo "  splitting into $totalParts part(s)..."

    # 1. Initiate upload.
    local titleJSON
    titleJSON=$(python3 -c 'import json,sys; print(json.dumps(sys.stdin.read()))' <<<"$title")
    local initResponse
    initResponse=$(curl -s -w "\n%{http_code}" \
        -X POST "$HOST/uploads" \
        -H "Authorization: Bearer $TOKEN" \
        -H "Content-Type: application/json" \
        -d "{\"title\":$titleJSON,\"total_parts\":$totalParts}")
    local initStatus="${initResponse##*$'\n'}"
    local initBody="${initResponse%$'\n'*}"

    if [ "$initStatus" != "201" ]; then
        echo "  ERROR initiating upload: HTTP $initStatus — $initBody"
        return 1
    fi
    local uploadID
    uploadID=$(echo "$initBody" | grep -o '"upload_id":"[^"]*"' | cut -d'"' -f4)
    echo "  upload_id: $uploadID"

    # 2. Upload each part.
    local partNum=1
    for partFile in "${parts[@]}"; do
        echo "  uploading part $partNum/$totalParts..."
        local partResponse
        partResponse=$(curl -s -w "\n%{http_code}" \
            -X PUT "$HOST/uploads/$uploadID/parts/$partNum" \
            -H "Authorization: Bearer $TOKEN" \
            -H "Content-Type: application/octet-stream" \
            --data-binary "@$partFile")
        local partStatus="${partResponse##*$'\n'}"
        if [ "$partStatus" != "204" ]; then
            echo "  ERROR uploading part $partNum: HTTP $partStatus — ${partResponse%$'\n'*}"
            return 1
        fi
        partNum=$((partNum + 1))
    done

    # 3. Complete upload.
    echo "  completing upload..."
    local completeResponse
    completeResponse=$(curl -s -w "\n%{http_code}" \
        -X POST "$HOST/uploads/$uploadID/complete" \
        -H "Authorization: Bearer $TOKEN")
    local completeStatus="${completeResponse##*$'\n'}"
    local completeBody="${completeResponse%$'\n'*}"

    if [ "$completeStatus" != "202" ]; then
        echo "  ERROR completing upload: HTTP $completeStatus — $completeBody"
        return 1
    fi

    local sheetID
    local manifestURL
    sheetID=$(echo "$completeBody" | grep -o '"id":"[^"]*"' | cut -d'"' -f4)
    manifestURL=$(echo "$completeBody" | grep -o '"manifest_url":"[^"]*"' | cut -d'"' -f4)
    echo "  id:           $sheetID"
    echo "  manifest_url: $manifestURL"
    echo ""
}

echo "Scanning: $SCAN_DIR"
echo ""

failCount=0
for filePath in "$SCAN_DIR"/*.tif "$SCAN_DIR"/*.tiff; do
    [ -f "$filePath" ] || continue
    upload_file "$filePath" || failCount=$((failCount + 1))
done

if [ "$failCount" -gt 0 ]; then
    echo "WARNING: $failCount upload(s) failed."
    exit 1
fi

echo "All uploads queued. List sheets:"
echo "  curl -s -H \"Authorization: Bearer \$TOKEN\" $HOST/sheets | jq ."
