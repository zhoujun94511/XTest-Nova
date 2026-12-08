//go:build arm

package runtimebundle

import "embed"

const embeddedManifestFile = "manifest-armv7.json"

// assets contains release-signed runtime components for armv7.
// Validation fixtures and target applications are intentionally excluded.
//
//go:embed assets/manifest-armv7.json assets/xtest-nova-runner.jar assets/xtest-nova-companion.apk assets/xtest-nova-uiautomator-host.apk assets/xtest-nova-uiautomator-test-armv7.apk
var assets embed.FS
