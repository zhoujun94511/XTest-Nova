package exploration

import (
	"context"
	"strings"
	"time"
	"unicode"
)

// Android's modular Photo Picker and MediaStore supply their own localized
// accessibility strings. Only query these resources for the system picker.
const pickerResourceLookup = `
pkg=$1
for key in albums_nav_button_label categories_nav_button_label photo item_content_desc selected_item_content_desc selection_size_description done_button_label; do
  value=$(cmd overlay lookup "$pkg" "$pkg:string/photopicker_$key" 2>/dev/null) && printf '%s\t%s\n' "$key" "$value"
done
for provider in "$pkg" com.android.providers.media.module com.google.android.providers.media.module; do
  value=$(cmd overlay lookup "$provider" "$provider:string/device_folders_collection_display_name" 2>/dev/null) && { printf 'device\t%s\n' "$value"; break; }
done
exit 0`

type pickerLocaleCache struct {
	pkg   string
	until time.Time
	words map[string]string
}

func (m *Manager) pickerWords(ctx context.Context, pkg string) map[string]string {
	if !isSystemPicker(pkg) {
		return nil
	}
	m.mu.Lock()
	cached := m.pickerLocale
	m.mu.Unlock()
	if cached.pkg == pkg && time.Now().Before(cached.until) {
		return cached.words
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := m.executor.Run(probe, "sh", "-c", pickerResourceLookup, "nova-picker", pkg)
	if err != nil {
		return nil
	}
	words := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if ok && value != "" {
			words[key] = value
		}
	}
	m.mu.Lock()
	m.pickerLocale = pickerLocaleCache{pkg: pkg, until: time.Now().Add(15 * time.Second), words: words}
	m.mu.Unlock()
	return words
}

func pickerPlaceholder(value, template, marker string) (string, bool) {
	prefix, suffix, found := strings.Cut(template, marker)
	if !found || !strings.HasPrefix(value, prefix) || !strings.HasSuffix(value, suffix) || len(value) <= len(prefix)+len(suffix) {
		return "", false
	}
	return value[len(prefix) : len(value)-len(suffix)], true
}

// Formatted counts can use the locale's decimal digits. Consecutive Unicode
// decimal digit sets each contain 0 through 9 in ascending order.
func pickerCountOne(value string) (one, valid bool) {
	for _, digit := range value {
		if !unicode.IsDigit(digit) {
			return false, false
		}
	}
	digits := []rune(value)
	if len(digits) != 1 {
		return false, len(digits) > 0
	}
	return decimalDigitValue(digits[0]) == 1, true
}

// digit must belong to the Unicode decimal digit category.
func decimalDigitValue(digit rune) int {
	if digit >= '0' && digit <= '9' {
		return int(digit - '0')
	}
	first := digit
	for unicode.IsDigit(first - 1) {
		first--
	}
	return int((digit - first) % 10)
}

func canonicalPickerLabel(value string, words map[string]string) string {
	if value == "" || len(words) == 0 {
		return value
	}
	switch value {
	case words["albums_nav_button_label"], words["categories_nav_button_label"]:
		return "Albums"
	case words["device"]:
		return "On this device"
	case words["done_button_label"]:
		return "Done"
	}
	if count, ok := pickerPlaceholder(value, words["selection_size_description"], "%1$s"); ok {
		if one, valid := pickerCountOne(count); valid {
			if one {
				return "1 selected"
			}
			return "multiple selected"
		}
	}
	if photo := words["photo"]; photo != "" {
		for _, form := range []struct{ key, label string }{
			{"selected_item_content_desc", "selected photo taken on "},
			{"item_content_desc", "photo taken on "},
		} {
			template := words[form.key]
			if strings.Contains(template, "%1$s") {
				if date, ok := pickerPlaceholder(value, strings.ReplaceAll(template, "%1$s", photo), "%2$s"); ok {
					return form.label + date
				}
			}
		}
	}
	return value
}
