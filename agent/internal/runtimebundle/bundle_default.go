//go:build !arm

package runtimebundle

import "embed"

const embeddedManifestFile = "manifest-arm64.json"

// assets contains release-signed runtime components for arm64 (and host tests).
// Validation fixtures and target applications are intentionally excluded.
//
//go:embed assets/manifest-arm64.json assets/xtest-nova-runner.jar assets/xtest-nova-companion.apk assets/xtest-nova-uiautomator-host.apk assets/xtest-nova-uiautomator-test-arm64.apk
var assets embed.FS
