# ABOUTME: Builds the release executable and assembles the macOS menu bar bundle.
# ABOUTME: Signs in place with an ad-hoc identity and verifies the result without installing it.

set -eu
cd "$(dirname "$0")"

# Swift Build rejects the requested 27.3 deployment target with an earlier 27.x SDK.
case "$(xcrun --sdk macosx --show-sdk-version)" in
    27.[012]|27.[012].*) set -- --build-system native ;;
    *) set -- ;;
esac
swift build -c release "$@"
binary=$(swift build -c release "$@" --show-bin-path)/Acquacalda
app="$PWD/dist/Acquacalda.app"
mkdir -p "$app/Contents/MacOS"
cp "$binary" "$app/Contents/MacOS/Acquacalda.next"
mv -f "$app/Contents/MacOS/Acquacalda.next" "$app/Contents/MacOS/Acquacalda"
cat > "$app/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleName</key><string>Acquacalda</string>
    <key>CFBundleExecutable</key><string>Acquacalda</string>
    <key>CFBundleIdentifier</key><string>local.acquacalda.app</string>
    <key>CFBundlePackageType</key><string>APPL</string>
    <key>CFBundleDevelopmentRegion</key><string>it</string>
    <key>CFBundleShortVersionString</key><string>0.2.0</string>
    <key>CFBundleVersion</key><string>2</string>
    <key>LSMinimumSystemVersion</key><string>27.3</string>
    <key>LSUIElement</key><true/>
    <key>NSCalendarsFullAccessUsageDescription</key>
    <string>Acquacalda legge il calendario scelto per mostrare gli eventi nei grafici e inviare titolo, inizio e fine al servizio locale per simulare il fabbisogno di acqua calda.</string>
</dict>
</plist>
PLIST
plutil -lint "$app/Contents/Info.plist"
codesign --force --sign - --identifier local.acquacalda.app "$app"
codesign --verify --strict "$app"
printf 'App pronta in %s\n' "$app"
