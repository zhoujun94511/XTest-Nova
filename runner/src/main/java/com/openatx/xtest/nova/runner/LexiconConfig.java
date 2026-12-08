package com.openatx.xtest.nova.runner;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.*;

/**
 * Unified multi-locale exploration lexicon loader shared with Go Agent and
 * UiAutomator vision via exploration-lexicon.json. Zero external dependencies
 * (pure JDK 8) with optional device-side override file, UTF-8 BOM tolerance,
 * precomputed immutable sets, strict key validation, and merge-append safety
 * invariants.
 */
final class LexiconConfig {
    private static final String SCHEMA_VERSION = "xtest-nova-lexicon/v1";
    private static final String RESOURCE_PATH = "/lexicon/exploration-lexicon.json";
    private static final String DEFAULT_OVERRIDE_PATH = "/data/local/tmp/xtest-nova-lexicon.json";
    private static final Set<String> EXACT_CASE_PACKAGE_KEYS = Collections.unmodifiableSet(new HashSet<>(Arrays.asList(
            "permissionControllers", "reviewControllers", "systemPickers", "systemSettings")));

    private static volatile LexiconConfig CURRENT = loadDefault();

    final Map<String, List<String>> packages;
    final Map<String, List<String>> safety;
    final Map<String, List<String>> scenes;
    final Map<String, Set<String>> safetySets;
    final Map<String, Set<String>> sceneSets;
    final Map<String, TermMatcher> safetyMatchers;
    final Map<String, TermMatcher> sceneMatchers;
    final Set<String> knownPackageKeys;
    final Set<String> knownSafetyKeys;
    final Set<String> knownSceneKeys;
    final Set<String> locales;

    /**
     * Immutable script-partitioned substring matcher (pure JDK 8, zero
     * allocations on lookup). ASCII-only inputs skip non-ASCII multi-locale
     * terms (CJK/Kana/Hangul/Thai/Cyrillic/Arabic/accented Latin) in O(1).
     */
    static final class TermMatcher {
        static final TermMatcher EMPTY = new TermMatcher(new String[0], new String[0]);
        final String[] ascii;
        final String[] nonAscii;

        TermMatcher(String[] ascii, String[] nonAscii) {
            this.ascii = ascii;
            this.nonAscii = nonAscii;
        }

        static TermMatcher of(Collection<String> terms) {
            if (terms == null || terms.isEmpty()) return EMPTY;
            List<String> a = new ArrayList<>();
            List<String> na = new ArrayList<>();
            for (String t : terms) {
                if (t == null || t.isEmpty()) continue;
                if (isAsciiOnly(t)) a.add(t);
                else na.add(t);
            }
            return new TermMatcher(a.toArray(new String[0]), na.toArray(new String[0]));
        }

        static boolean isAsciiOnly(String s) {
            for (int i = 0, n = s.length(); i < n; i++) {
                if (s.charAt(i) >= 0x80) return false;
            }
            return true;
        }

        boolean containsIn(String value) {
            if (value == null || value.isEmpty()) return false;
            for (String term : ascii) {
                if (value.contains(term)) return true;
            }
            if (nonAscii.length == 0 || isAsciiOnly(value)) return false;
            for (String term : nonAscii) {
                if (value.contains(term)) return true;
            }
            return false;
        }
    }

    private LexiconConfig(
            Map<String, List<String>> packages,
            Map<String, List<String>> safety,
            Map<String, List<String>> scenes,
            Set<String> knownPackageKeys,
            Set<String> knownSafetyKeys,
            Set<String> knownSceneKeys,
            Set<String> locales) {
        this.packages = packages;
        this.safety = safety;
        this.scenes = scenes;
        this.safetySets = toSetMap(safety);
        this.sceneSets = toSetMap(scenes);
        this.safetyMatchers = toMatcherMap(safety);
        this.sceneMatchers = toMatcherMap(scenes);
        this.knownPackageKeys = knownPackageKeys;
        this.knownSafetyKeys = knownSafetyKeys;
        this.knownSceneKeys = knownSceneKeys;
        this.locales = locales;
    }

    static LexiconConfig current() {
        return CURRENT;
    }

    String[] pkgArray(String key) {
        if (!knownPackageKeys.contains(key)) {
            throw new IllegalArgumentException("Unknown lexicon packages key: " + key);
        }
        return toArray(packages.get(key));
    }

    String[] safetyArray(String key) {
        if (!knownSafetyKeys.contains(key)) {
            throw new IllegalArgumentException("Unknown lexicon safety key: " + key);
        }
        return toArray(safety.get(key));
    }

    Set<String> safetySet(String key) {
        if (!knownSafetyKeys.contains(key)) {
            throw new IllegalArgumentException("Unknown lexicon safety key: " + key);
        }
        Set<String> set = safetySets.get(key);
        return set == null ? Collections.emptySet() : set;
    }

    TermMatcher safetyMatcher(String key) {
        if (!knownSafetyKeys.contains(key)) {
            throw new IllegalArgumentException("Unknown lexicon safety key: " + key);
        }
        TermMatcher m = safetyMatchers.get(key);
        return m == null ? TermMatcher.EMPTY : m;
    }

    String[] sceneArray(String key) {
        if (!knownSceneKeys.contains(key)) {
            throw new IllegalArgumentException("Unknown lexicon scene key: " + key);
        }
        return toArray(scenes.get(key));
    }

    Set<String> sceneSet(String key) {
        if (!knownSceneKeys.contains(key)) {
            throw new IllegalArgumentException("Unknown lexicon scene key: " + key);
        }
        Set<String> set = sceneSets.get(key);
        return set == null ? Collections.emptySet() : set;
    }

    TermMatcher sceneMatcher(String key) {
        if (!knownSceneKeys.contains(key)) {
            throw new IllegalArgumentException("Unknown lexicon scene key: " + key);
        }
        TermMatcher m = sceneMatchers.get(key);
        return m == null ? TermMatcher.EMPTY : m;
    }

    private static String[] toArray(List<String> list) {
        if (list == null || list.isEmpty()) return new String[0];
        return list.toArray(new String[0]);
    }

    private static Map<String, Set<String>> toSetMap(Map<String, List<String>> source) {
        Map<String, Set<String>> out = new HashMap<>(source.size());
        for (Map.Entry<String, List<String>> e : source.entrySet()) {
            List<String> v = e.getValue();
            if (v == null || v.isEmpty()) {
                out.put(e.getKey(), Collections.emptySet());
            } else {
                out.put(e.getKey(), Collections.unmodifiableSet(new LinkedHashSet<>(v)));
            }
        }
        return Collections.unmodifiableMap(out);
    }

    private static Map<String, TermMatcher> toMatcherMap(Map<String, List<String>> source) {
        Map<String, TermMatcher> out = new HashMap<>(source.size());
        for (Map.Entry<String, List<String>> e : source.entrySet()) {
            out.put(e.getKey(), TermMatcher.of(e.getValue()));
        }
        return Collections.unmodifiableMap(out);
    }

    private static LexiconConfig loadDefault() {
        Map<String, Object> base = parseResource();
        String overridePath = System.getProperty("xtest.nova.lexicon.path");
        if (overridePath == null || overridePath.trim().isEmpty()) {
            overridePath = System.getenv("XTEST_NOVA_LEXICON_PATH");
        }
        if (overridePath == null || overridePath.trim().isEmpty()) {
            overridePath = DEFAULT_OVERRIDE_PATH;
        }
        Map<String, Object> override = parseOptionalFile(overridePath);
        return buildConfig(base, override);
    }

    static LexiconConfig buildWithOverrideJson(String overrideJson) {
        Map<String, Object> base = parseResource();
        Map<String, Object> override = parseJsonObject(overrideJson, false);
        return buildConfig(base, override);
    }

    @SuppressWarnings("unchecked")
    private static Map<String, Object> parseResource() {
        try (InputStream in = LexiconConfig.class.getResourceAsStream(RESOURCE_PATH)) {
            if (in == null) {
                throw new IllegalStateException("Missing embedded lexicon resource: " + RESOURCE_PATH);
            }
            return parseJsonObject(readAllUtf8(in), true);
        } catch (RuntimeException e) {
            throw e;
        } catch (Exception e) {
            throw new IllegalStateException("Failed to load embedded lexicon: " + e.getMessage(), e);
        }
    }

    @SuppressWarnings("unchecked")
    private static Map<String, Object> parseJsonObject(String raw, boolean requireSchema) {
        String text = stripUtf8Bom(raw);
        Object parsed = new MiniJsonParser(text).parseDocument();
        if (!(parsed instanceof Map)) {
            throw new IllegalArgumentException("Lexicon JSON root must be an object");
        }
        Map<String, Object> root = (Map<String, Object>) parsed;
        Object version = root.get("schemaVersion");
        if (version != null && !"".equals(version) && !SCHEMA_VERSION.equals(version)) {
            throw new IllegalArgumentException("Unsupported lexicon schemaVersion: " + version);
        }
        if (requireSchema && !SCHEMA_VERSION.equals(version)) {
            throw new IllegalArgumentException("Embedded lexicon missing schemaVersion: " + SCHEMA_VERSION);
        }
        return root;
    }

    private static Map<String, Object> parseOptionalFile(String path) {
        if (path == null || path.trim().isEmpty()) return null;
        File file = new File(path.trim());
        if (!file.isFile() || !file.canRead()) return null;
        try (InputStream in = new FileInputStream(file)) {
            return parseJsonObject(readAllUtf8(in), false);
        } catch (Exception err) {
            System.err.println("LexiconConfig: ignoring override " + path + " (using embedded defaults): " + err.getMessage());
            return null;
        }
    }

    @SuppressWarnings("unchecked")
    private static LexiconConfig buildConfig(Map<String, Object> base, Map<String, Object> override) {
        boolean replacePackages = override != null && Boolean.TRUE.equals(override.get("replacePackages"));
        boolean replaceLocales = override != null && Boolean.TRUE.equals(override.get("replaceLocales"));

        Map<String, Object> basePackages = asObjectMap(base.get("packages"));
        Map<String, List<String>> pkgMap = mergePackageMap(
                basePackages,
                override == null ? null : asObjectMap(override.get("packages")),
                replacePackages);

        Map<String, Object> baseSafety = asObjectMap(base.get("safety"));
        // Safety guardrails are strictly merge-append ONLY.
        Map<String, List<String>> safetyMap = mergeListMap(
                baseSafety,
                override == null ? null : asObjectMap(override.get("safety")),
                false,
                true);

        Map<String, Object> baseLocales = asObjectMap(base.get("locales"));
        Set<String> knownSceneKeys = new HashSet<>();
        for (Object localeVal : baseLocales.values()) {
            knownSceneKeys.addAll(asObjectMap(localeVal).keySet());
        }

        Map<String, Object> overLocales = override == null ? null : asObjectMap(override.get("locales"));
        Map<String, Map<String, Object>> mergedLocales = new TreeMap<>();
        if (!replaceLocales || overLocales == null || overLocales.isEmpty()) {
            for (Map.Entry<String, Object> e : baseLocales.entrySet()) {
                mergedLocales.put(e.getKey(), asObjectMap(e.getValue()));
            }
        }
        if (overLocales != null) {
            for (Map.Entry<String, Object> e : overLocales.entrySet()) {
                Map<String, Object> incoming = asObjectMap(e.getValue());
                knownSceneKeys.addAll(incoming.keySet());
                Map<String, Object> existing = mergedLocales.get(e.getKey());
                if (existing == null || replaceLocales) {
                    mergedLocales.put(e.getKey(), incoming);
                } else {
                    Map<String, Object> combined = new LinkedHashMap<>(existing);
                    for (Map.Entry<String, Object> f : incoming.entrySet()) {
                        List<Object> joined = new ArrayList<>();
                        if (existing.get(f.getKey()) instanceof List) {
                            joined.addAll((List<Object>) existing.get(f.getKey()));
                        }
                        if (f.getValue() instanceof List) {
                            joined.addAll((List<Object>) f.getValue());
                        }
                        combined.put(f.getKey(), joined);
                    }
                    mergedLocales.put(e.getKey(), combined);
                }
            }
        }

        Map<String, LinkedHashSet<String>> sceneSets = new HashMap<>();
        for (Map<String, Object> localeObj : mergedLocales.values()) {
            for (Map.Entry<String, Object> entry : localeObj.entrySet()) {
                if (!(entry.getValue() instanceof List)) continue;
                LinkedHashSet<String> acc = sceneSets.computeIfAbsent(entry.getKey(), k -> new LinkedHashSet<>());
                for (Object item : (List<Object>) entry.getValue()) {
                    if (item instanceof String) {
                        String norm = ((String) item).trim().toLowerCase(Locale.ROOT);
                        if (!norm.isEmpty()) acc.add(norm);
                    }
                }
            }
        }
        Map<String, List<String>> sceneMap = new HashMap<>(sceneSets.size());
        for (Map.Entry<String, LinkedHashSet<String>> e : sceneSets.entrySet()) {
            sceneMap.put(e.getKey(), Collections.unmodifiableList(new ArrayList<>(e.getValue())));
        }
        return new LexiconConfig(
                Collections.unmodifiableMap(pkgMap),
                Collections.unmodifiableMap(safetyMap),
                Collections.unmodifiableMap(sceneMap),
                Collections.unmodifiableSet(new HashSet<>(pkgMap.keySet())),
                Collections.unmodifiableSet(new HashSet<>(safetyMap.keySet())),
                Collections.unmodifiableSet(knownSceneKeys),
                Collections.unmodifiableSet(new TreeSet<>(mergedLocales.keySet())));
    }

    @SuppressWarnings("unchecked")
    private static Map<String, List<String>> mergePackageMap(
            Map<String, Object> base,
            Map<String, Object> over,
            boolean replace) {
        Set<String> keys = new LinkedHashSet<>(base.keySet());
        if (over != null) keys.addAll(over.keySet());
        Map<String, List<String>> out = new HashMap<>(keys.size());
        for (String key : keys) {
            boolean lowerCase = !EXACT_CASE_PACKAGE_KEYS.contains(key);
            LinkedHashSet<String> acc = new LinkedHashSet<>();
            List<Object> overList = (over != null && over.get(key) instanceof List) ? (List<Object>) over.get(key) : null;
            if (!(replace && overList != null && !overList.isEmpty())) {
                Object bv = base.get(key);
                if (bv instanceof List) {
                    addStrings(acc, (List<Object>) bv, lowerCase);
                }
            }
            if (overList != null) {
                addStrings(acc, overList, lowerCase);
            }
            out.put(key, Collections.unmodifiableList(new ArrayList<>(acc)));
        }
        return out;
    }

    @SuppressWarnings("unchecked")
    private static Map<String, List<String>> mergeListMap(
            Map<String, Object> base,
            Map<String, Object> over,
            boolean replace,
            boolean lowerCase) {
        Set<String> keys = new LinkedHashSet<>(base.keySet());
        if (over != null) keys.addAll(over.keySet());
        Map<String, List<String>> out = new HashMap<>(keys.size());
        for (String key : keys) {
            LinkedHashSet<String> acc = new LinkedHashSet<>();
            List<Object> overList = (over != null && over.get(key) instanceof List) ? (List<Object>) over.get(key) : null;
            if (!(replace && overList != null && !overList.isEmpty())) {
                Object bv = base.get(key);
                if (bv instanceof List) {
                    addStrings(acc, (List<Object>) bv, lowerCase);
                }
            }
            if (overList != null) {
                addStrings(acc, overList, lowerCase);
            }
            out.put(key, Collections.unmodifiableList(new ArrayList<>(acc)));
        }
        return out;
    }

    private static void addStrings(Set<String> acc, List<Object> items, boolean lowerCase) {
        for (Object item : items) {
            if (item instanceof String) {
                String s = ((String) item).trim();
                if (lowerCase) s = s.toLowerCase(Locale.ROOT);
                if (!s.isEmpty()) acc.add(s);
            }
        }
    }

    @SuppressWarnings("unchecked")
    private static Map<String, Object> asObjectMap(Object obj) {
        if (obj instanceof Map) return (Map<String, Object>) obj;
        return Collections.emptyMap();
    }

    private static String stripUtf8Bom(String s) {
        if (s != null && !s.isEmpty() && s.charAt(0) == '\uFEFF') {
            return s.substring(1);
        }
        return s == null ? "" : s;
    }

    private static String readAllUtf8(InputStream in) throws Exception {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        byte[] buf = new byte[4096];
        int n;
        while ((n = in.read(buf)) >= 0) {
            out.write(buf, 0, n);
        }
        return new String(out.toByteArray(), StandardCharsets.UTF_8);
    }

    static void selfTest() {
        LexiconConfig cfg = current();
        if (cfg.locales.size() < 14) {
            throw new AssertionError("Expected at least 14 locales, got " + cfg.locales.size());
        }
        if (cfg.safetyArray("sensitiveInputs").length == 0) {
            throw new AssertionError("sensitiveInputs safety table must not be empty");
        }
        if (cfg.sceneSet("handoffLabels") != cfg.sceneSet("handoffLabels")) {
            throw new AssertionError("sceneSet must return precomputed immutable set without reallocating");
        }
        TermMatcher sensitive = cfg.safetyMatcher("sensitiveInputs");
        if (sensitive.ascii.length == 0 || sensitive.nonAscii.length == 0) {
            throw new AssertionError("sensitiveInputs TermMatcher must partition ASCII and non-ASCII terms");
        }
        if (!sensitive.containsIn("enter password") || !sensitive.containsIn("请输入密码") || sensitive.containsIn("search_query")) {
            throw new AssertionError("TermMatcher ASCII/non-ASCII matching invariant broken");
        }
        boolean unknownRejected = false;
        try {
            cfg.safetyArray("nonExistentSafetyKey");
        } catch (IllegalArgumentException expected) {
            unknownRejected = true;
        }
        if (!unknownRejected) {
            throw new AssertionError("Unknown safety key must fail fast");
        }
        // UTF-8 BOM + lowercase normalization of adActivityMarkers + safety merge-append invariance.
        String bomOverride = "\uFEFF{\"schemaVersion\":\"xtest-nova-lexicon/v1\",\"replaceLocales\":true,"
                + "\"packages\":{\"adActivityMarkers\":[\"com.Example.CustomAd.\"]},"
                + "\"safety\":{\"sensitiveInputs\":[\"custom_secret_token\"]},"
                + "\"locales\":{\"sw\":{\"consentMarkers\":[\"masharti\"]}}}";
        LexiconConfig merged = buildWithOverrideJson(bomOverride);
        if (!merged.safetySet("sensitiveInputs").contains("password")
                || !merged.safetySet("sensitiveInputs").contains("custom_secret_token")) {
            throw new AssertionError("Override failed safety merge-append invariant");
        }
        boolean foundLowerAd = false;
        for (String m : merged.pkgArray("adActivityMarkers")) {
            if ("com.example.customad.".equals(m)) foundLowerAd = true;
        }
        if (!foundLowerAd) {
            throw new AssertionError("adActivityMarkers override was not lowercased");
        }
        boolean trailingRejected = false;
        try {
            buildWithOverrideJson("{} trailing_garbage");
        } catch (IllegalArgumentException expected) {
            trailingRejected = true;
        }
        if (!trailingRejected) {
            throw new AssertionError("MiniJsonParser failed to reject trailing garbage");
        }
        System.out.println("LexiconConfig self-test passed");
    }

    /** Minimal strict RFC-8259 JSON parser (pure JDK 8, zero dependencies). */
    private static final class MiniJsonParser {
        private final String src;
        private int pos;

        MiniJsonParser(String src) {
            this.src = src;
        }

        Object parseDocument() {
            Object val = parseValue();
            skipWs();
            if (pos != src.length()) {
                throw new IllegalArgumentException("Unexpected trailing token at " + pos);
            }
            return val;
        }

        Object parseValue() {
            skipWs();
            if (pos >= src.length()) throw new IllegalArgumentException("Unexpected EOF");
            char c = src.charAt(pos);
            if (c == '{') return parseObject();
            if (c == '[') return parseArray();
            if (c == '"') return parseString();
            if (c == 't' && src.startsWith("true", pos)) { pos += 4; return Boolean.TRUE; }
            if (c == 'f' && src.startsWith("false", pos)) { pos += 5; return Boolean.FALSE; }
            if (c == 'n' && src.startsWith("null", pos)) { pos += 4; return null; }
            if (c == '-' || (c >= '0' && c <= '9')) return parseNumber();
            throw new IllegalArgumentException("Unexpected char '" + c + "' at " + pos);
        }

        private Map<String, Object> parseObject() {
            pos++; // '{'
            Map<String, Object> map = new LinkedHashMap<>();
            skipWs();
            if (pos < src.length() && src.charAt(pos) == '}') {
                pos++;
                return map;
            }
            while (true) {
                skipWs();
                String key = parseString();
                skipWs();
                if (pos >= src.length() || src.charAt(pos) != ':') {
                    throw new IllegalArgumentException("Expected ':' at " + pos);
                }
                pos++;
                map.put(key, parseValue());
                skipWs();
                if (pos >= src.length()) throw new IllegalArgumentException("Unterminated object");
                char next = src.charAt(pos++);
                if (next == '}') return map;
                if (next != ',') throw new IllegalArgumentException("Expected ',' or '}' at " + (pos - 1));
            }
        }

        private List<Object> parseArray() {
            pos++; // '['
            List<Object> list = new ArrayList<>();
            skipWs();
            if (pos < src.length() && src.charAt(pos) == ']') {
                pos++;
                return list;
            }
            while (true) {
                list.add(parseValue());
                skipWs();
                if (pos >= src.length()) throw new IllegalArgumentException("Unterminated array");
                char next = src.charAt(pos++);
                if (next == ']') return list;
                if (next != ',') throw new IllegalArgumentException("Expected ',' or ']' at " + (pos - 1));
            }
        }

        private String parseString() {
            if (pos >= src.length() || src.charAt(pos) != '"') {
                throw new IllegalArgumentException("Expected '\"' at " + pos);
            }
            pos++;
            StringBuilder sb = new StringBuilder();
            while (pos < src.length()) {
                char c = src.charAt(pos++);
                if (c == '"') return sb.toString();
                if (c == '\\') {
                    if (pos >= src.length()) throw new IllegalArgumentException("Incomplete escape");
                    char esc = src.charAt(pos++);
                    switch (esc) {
                        case '"': case '\\': case '/': sb.append(esc); break;
                        case 'b': sb.append('\b'); break;
                        case 'f': sb.append('\f'); break;
                        case 'n': sb.append('\n'); break;
                        case 'r': sb.append('\r'); break;
                        case 't': sb.append('\t'); break;
                        case 'u':
                            if (pos + 4 > src.length()) {
                                throw new IllegalArgumentException("Truncated unicode escape at " + pos);
                            }
                            String hex = src.substring(pos, pos + 4);
                            sb.append((char) Integer.parseInt(hex, 16));
                            pos += 4;
                            break;
                        default:
                            throw new IllegalArgumentException("Invalid escape \\" + esc);
                    }
                } else {
                    sb.append(c);
                }
            }
            throw new IllegalArgumentException("Unterminated string");
        }

        private Number parseNumber() {
            int start = pos;
            while (pos < src.length()) {
                char c = src.charAt(pos);
                if ((c >= '0' && c <= '9') || c == '-' || c == '+' || c == '.' || c == 'e' || c == 'E') {
                    pos++;
                } else {
                    break;
                }
            }
            String token = src.substring(start, pos);
            return token.indexOf('.') >= 0 || token.indexOf('e') >= 0 || token.indexOf('E') >= 0
                    ? Double.parseDouble(token) : Long.parseLong(token);
        }

        private void skipWs() {
            while (pos < src.length()) {
                char c = src.charAt(pos);
                if (c == ' ' || c == '\t' || c == '\r' || c == '\n') pos++;
                else break;
            }
        }
    }
}
