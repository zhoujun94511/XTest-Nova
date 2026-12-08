package sessionpolicy

import "testing"

func TestValidPackage(t *testing.T) {
	for _, valid := range []string{"com.example.app", "org.sample_1.demo2"} {
		if !ValidPackage(valid) {
			t.Fatalf("expected valid package: %q", valid)
		}
	}
	for _, invalid := range []string{"", "single", "com.example..app", "1com.example", "com.example/Main", "com.example app"} {
		if ValidPackage(invalid) {
			t.Fatalf("expected invalid package: %q", invalid)
		}
	}
}

func TestParseBounds(t *testing.T) {
	l, top, r, b, ok := ParseBounds(" [-10,20][300,400] ")
	if !ok || l != -10 || top != 20 || r != 300 || b != 400 {
		t.Fatalf("ParseBounds valid failed: %d,%d,%d,%d ok=%v", l, top, r, b, ok)
	}
	for _, invalid := range []string{"", "[10,10][10,20]", "[20,10][10,20]", "bad[0,0][10,10]", "[a,0][10,10]"} {
		if _, _, _, _, ok := ParseBounds(invalid); ok {
			t.Fatalf("expected invalid bounds for %q", invalid)
		}
	}
}

func TestParseDisplaySize(t *testing.T) {
	if w, h, ok := ParseDisplaySize("Physical size: 1440x3200\nOverride size: 1080x2400\n"); !ok || w != 1080 || h != 2400 {
		t.Fatalf("expected override size 1080x2400, got %dx%d ok=%v", w, h, ok)
	}
	if w, h, ok := ParseDisplaySize("Override size: 720x1600\nPhysical size: 1440x3200\n"); !ok || w != 720 || h != 1600 {
		t.Fatalf("expected override size regardless of order, got %dx%d ok=%v", w, h, ok)
	}
	if w, h, ok := ParseDisplaySize("Physical size: 1080x2400"); !ok || w != 1080 || h != 2400 {
		t.Fatalf("expected physical size 1080x2400, got %dx%d ok=%v", w, h, ok)
	}
	for _, invalid := range []string{"", "Physical size: 0x2400", "Physical size: bad", "Other size: 1080x2400"} {
		if _, _, ok := ParseDisplaySize(invalid); ok {
			t.Fatalf("expected invalid display size for %q", invalid)
		}
	}
}
