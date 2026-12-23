#!/bin/sh
set -eu

fail() {
  echo "focus-export: $*" >&2
  exit 1
}

fetch() {
  curl --fail --silent --show-error --connect-timeout 10 --retry 5 "$@"
}

last_day() {
  case $2 in
    04 | 06 | 09 | 11) echo 30 ;;
    02)
      if [ $(($1 % 400)) -eq 0 ] || { [ $(($1 % 4)) -eq 0 ] && [ $(($1 % 100)) -ne 0 ]; }; then
        echo 29
      else
        echo 28
      fi
      ;;
    *) echo 31 ;;
  esac
}

case $MONTHS_BACK in
  "" | *[!0-9]*) fail "MONTHS_BACK must be a whole number, not '$MONTHS_BACK'" ;;
esac

today=$(date -u +%Y-%m-%d)
month=${today#*-}
month=${month%-*}
newest=$((${today%%-*} * 12 + ${month#0} - 1))
if [ "${today##*-}" = 01 ]; then
  newest=$((newest - 1))
fi

secret=$(cat "$CLIENT_SECRET_FILE")
file=focus.$FORMAT
back=0
while [ "$back" -le "$MONTHS_BACK" ]; do
  year=$(((newest - back) / 12))
  month=$(printf %02d $(((newest - back) % 12 + 1)))
  last=$(last_day "$year" "$month")
  dir=$WORK_DIR/billing_period=$year-$month

  answer=$(printf %s "$secret" |
    fetch --data grant_type=client_credentials --data-urlencode "client_id=$CLIENT_ID" \
      --data-urlencode client_secret@- ${SCOPE:+--data-urlencode "scope=$SCOPE"} "$TOKEN_URL") ||
    fail "$TOKEN_URL gave no token"
  token=$(printf %s "$answer" | sed -n 's/.*"access_token" *: *"\([^"]*\)".*/\1/p')
  if [ -z "$token" ]; then
    fail "$TOKEN_URL answered without an access_token"
  fi

  mkdir -p "$dir"
  answer=$(printf 'Authorization: Bearer %s\n' "$token" |
    fetch --header @- --output "$dir/$file" --write-out '%{http_code} %{content_type}' \
      "$PORTAL/api/v1/focus?version=$FOCUS_VERSION&format=$FORMAT&from=$year-$month-01&to=$year-$month-$last") ||
    fail "$PORTAL gave no FOCUS file for $year-$month"
  case $answer in
    "200 application/vnd.apache.parquet" | "200 text/csv"*) ;;
    *) fail "$PORTAL answered '$answer' instead of a FOCUS file for $year-$month" ;;
  esac

  bytes=$(($(wc -c <"$dir/$file")))
  sum=$(sha256sum "$dir/$file")
  printf '{"file":"%s","focus_version":"%s","bytes":%d,"sha256":"%s","created":"%s"}\n' \
    "$file" "$FOCUS_VERSION" "$bytes" "${sum%% *}" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$dir/manifest.json"
  echo "focus-export: $year-$month: $bytes bytes"
  back=$((back + 1))
done
