#!/bin/sh
# This script prepares the signing and notarization of the macOS release
# archives on a GitHub runner, using the secrets of the GitHub mirror (see
# docs/RELEASE.md). It imports the Developer ID certificate into a new
# keychain and writes the notary key to a file. Then it sets
# SIGNING_IDENTITY and the NOTARY_ variables for the later steps of the job.
# The command make release signs and notarizes the programs in these steps.
#
# The archives are signed ad hoc and are not notarized when the certificate
# is missing. They are signed with the certificate but are not notarized
# when the notary key is missing. The script prints a warning in both
# cases.
set -eu

if [ -z "${CERTIFICATE_P12_BASE64:-}" ]; then
  echo "::warning::The secrets for signing are not set. Therefore, the macOS archives are signed ad hoc and are not notarized. Gatekeeper blocks them after a download with a browser (see docs/RELEASE.md)."
  exit 0
fi

keychain=$RUNNER_TEMP/signing.keychain-db
keychain_password=$(openssl rand -hex 24)
security create-keychain -p "$keychain_password" "$keychain"
security set-keychain-settings -lut 21600 "$keychain"
security unlock-keychain -p "$keychain_password" "$keychain"
printf '%s' "$CERTIFICATE_P12_BASE64" | base64 --decode > "$RUNNER_TEMP/certificate.p12"
security import "$RUNNER_TEMP/certificate.p12" -k "$keychain" -P "$CERTIFICATE_PASSWORD" -T /usr/bin/codesign
rm -f "$RUNNER_TEMP/certificate.p12"
# This partition list permits codesign to use the key without a
# confirmation dialog.
security set-key-partition-list -S apple-tool:,apple: -s -k "$keychain_password" "$keychain" >/dev/null
# shellcheck disable=SC2046 # the list of keychains is split into its paths
security list-keychains -d user -s "$keychain" $(security list-keychains -d user | tr -d '"')
echo "SIGNING_IDENTITY=$SIGNING_IDENTITY" >> "$GITHUB_ENV"

if [ -z "${NOTARY_KEY_P8_BASE64:-}" ]; then
  echo "::warning::The notary key is not set. Therefore, the macOS archives are signed but are not notarized (see docs/RELEASE.md)."
  exit 0
fi
printf '%s' "$NOTARY_KEY_P8_BASE64" | base64 --decode > "$RUNNER_TEMP/notary.p8"
{
  echo "NOTARY_KEY_PATH=$RUNNER_TEMP/notary.p8"
  echo "NOTARY_KEY_ID=$NOTARY_KEY_ID"
  echo "NOTARY_ISSUER_ID=$NOTARY_ISSUER_ID"
} >> "$GITHUB_ENV"
