package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
)

const javaFingerprintVersion = "java-stack/v2"

// Java Object.toString() renders a binary class name and a 32-bit identity hash.
var javaObjectIdentity = regexp.MustCompile(`\b((?:[\w$]+\.)+[\w$]+|[A-Z_$][\w$]*)@[0-9a-fA-F]{1,8}\b`)

// Keep the exception/cause chain, the throwing frame and the first non-runtime
// frame for each cause. Callers below that point may take different routes to
// the same failure. Numeric message arguments and source lines remain meaningful.
func javaIssueFingerprint(stack []string) string {
	var parts []string
	var sawFrame, firstFrame, callerFrame bool
	for _, raw := range stack {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if len(parts) == 0 || strings.HasPrefix(line, "Caused by:") || strings.HasPrefix(line, "Suppressed:") {
			parts = append(parts, javaObjectIdentity.ReplaceAllString(line, "${1}@<instance>"))
			firstFrame, callerFrame = false, false
			continue
		}
		frame, ok := strings.CutPrefix(line, "at ")
		if !ok || callerFrame {
			continue
		}
		callerFrame = true
		for _, prefix := range []string{"android.", "androidx.", "com.android.internal.", "java.", "javax.", "kotlin.", "kotlinx.", "dalvik.", "libcore.", "sun."} {
			if strings.HasPrefix(frame, prefix) {
				callerFrame = false
				break
			}
		}
		if !firstFrame || callerFrame {
			parts = append(parts, frame)
		}
		firstFrame, sawFrame = true, true
	}
	if !sawFrame {
		return ""
	}
	sum := sha256.Sum256([]byte(javaFingerprintVersion + "\n" + strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:12])
}

func fingerprintArchivedJavaLog(log string) string {
	var stack []string
	for line := range strings.SplitSeq(log, "\n") {
		line = strings.TrimSpace(line)
		if len(stack) == 0 {
			if msg, ok := strings.CutPrefix(line, "Long Msg: "); ok {
				stack = append(stack, msg)
			}
		} else if strings.HasPrefix(line, "at ") || strings.HasPrefix(line, "Caused by:") || strings.HasPrefix(line, "Suppressed:") || strings.HasPrefix(line, "... ") {
			stack = append(stack, line)
		} else {
			break
		}
	}
	return javaIssueFingerprint(stack)
}

// Live and retained buffers may stop at different depths. Compare their shared
// raw frames to correlate one occurrence before applying issue normalization.
func compatibleJavaStacks(left, right []string) bool {
	for i := 0; i < min(len(left), len(right)); i++ {
		a, b := strings.TrimSpace(left[i]), strings.TrimSpace(right[i])
		if a == b {
			continue
		}
		if prefix, ok := strings.CutSuffix(a, " [truncated]"); ok && strings.HasPrefix(b, prefix) {
			continue
		}
		if prefix, ok := strings.CutSuffix(b, " [truncated]"); ok && strings.HasPrefix(a, prefix) {
			continue
		}
		return false
	}
	return true
}

// Nexus d1.o.b skips a leading run of framework-prefixed lines; d1.o.a
// concatenates the last skipped line and the first retained line. A custom
// exception at the head of the stack therefore supplies its own key.
func crashStackKey(lines []string) string {
	previous := ""
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		framework := false
		for _, prefix := range []string{"com.android.", "java", "android", "sun.", "org.", "dalvik.", "com.google.", "libcore."} {
			if strings.HasPrefix(line, prefix) {
				framework = true
				break
			}
		}
		if !framework {
			return previous + line
		}
		previous = line
	}
	return ""
}

// Select only this AndroidRuntime fatal block. The scoped log may contain
// copies of the same block from a second Android buffer.
func archivedJavaStack(lines []string, item archivedOccurrence) []string {
	if item.Kind != "java_crash" || item.PID <= 0 {
		return nil
	}
	start := archiveTime(item.diagnosticIncident)
	end, err := time.Parse(time.RFC3339Nano, item.LastSeenAt)
	if err != nil {
		end = start
	}
	var stack []string
	var thread string
	for _, line := range lines {
		pid, at := logcatHeader(line)
		if pid != item.PID || at.Before(start) || at.Sub(end) > 2*time.Second {
			continue
		}
		match := liveLogPrefix.FindStringSubmatch(line)
		if len(match) == 0 || match[1] != "AndroidRuntime" {
			continue
		}
		msg := strings.TrimSpace(match[2])
		if strings.HasPrefix(msg, "FATAL EXCEPTION:") {
			if thread != "" {
				break
			}
			if at.After(end) {
				continue
			}
			thread = strings.Fields(line)[2]
			continue
		}
		if thread == "" || strings.Fields(line)[2] != thread || strings.HasPrefix(msg, "Process:") {
			continue
		}
		if len(stack) > 0 && !strings.HasPrefix(msg, "at ") && !strings.HasPrefix(msg, "Caused by:") && !strings.HasPrefix(msg, "Suppressed:") && !strings.HasPrefix(msg, "... ") {
			break
		}
		if strings.HasPrefix(msg, "at ") {
			msg = "\t" + msg
		}
		stack = append(stack, msg)
	}
	return stack
}
