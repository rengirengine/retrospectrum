#!/bin/sh
# This script notarizes the signed programs in the directory of the first
# argument with an App Store Connect API key. Apple then keeps a ticket
# with the signature of each program. Gatekeeper retrieves these tickets
# online and permits the programs to run after a download, including a
# download of the tar archive. The script also staples the ticket to the
# notifier app, so that Gatekeeper can verify the app without a network
# connection.
#
# The API key is passed in these environment variables.
#
#   NOTARY_KEY_PATH    the .p8 file of the API key
#   NOTARY_KEY_ID      its key ID
#   NOTARY_ISSUER_ID   the issuer ID of the team
set -eu
staging=$1
submission="$staging.notarize.zip"

# notarytool accepts zip archives but not tar archives.
ditto -c -k --keepParent "$staging" "$submission"
xcrun notarytool submit "$submission" \
  --key "$NOTARY_KEY_PATH" --key-id "$NOTARY_KEY_ID" --issuer "$NOTARY_ISSUER_ID" --wait
rm -f "$submission"

for app in "$staging"/lib/retrospectrum/*.app; do
  if [ -d "$app" ]; then
    xcrun stapler staple "$app"
  fi
done
echo "notarized $staging"
