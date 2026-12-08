package com.openatx.xtest.nova.runner;

import java.util.Arrays;
import java.util.HashSet;
import java.util.Locale;
import java.util.Set;

/** Conservative filter for irreversible or externally fulfilled generic actions. */
final class SafetyActionPolicy {
    private static final Set<String> LANGUAGE_SETTING_LABELS = LexiconConfig.current().sceneSet("languageSettingLabels");

    private static final Set<String> LANGUAGE_OPTION_LABELS = LexiconConfig.current().sceneSet("languageOptionLabels");
    private static final Set<String> LANGUAGE_CONFIRM_LABELS = LexiconConfig.current().sceneSet("languageConfirmLabels");
    private static final Set<String> ONBOARDING_SKIP_MARKERS = LexiconConfig.current().sceneSet("onboardingSkipMarkers");
    private static final Set<String> ONBOARDING_FORWARD_MARKERS = LexiconConfig.current().sceneSet("onboardingForwardMarkers");
    private static final Set<String> VISIBLE_BACK_LABELS = LexiconConfig.current().sceneSet("visibleBackLabels");

    private static final LexiconConfig.TermMatcher INSTALL_OR_DOWNLOAD_MATCHER = LexiconConfig.current().safetyMatcher("installOrDownloadMarkers");

    private static final Set<String> BILLING_LABELS = LexiconConfig.current().safetySet("billingLabels");
    private static final java.util.regex.Pattern BILLING_SEPARATORS = java.util.regex.Pattern.compile("[\\p{P}\\s]+");
    private static final Set<String> BILLING_SUBMISSIONS = normalizedBillingSubmissions();

    private static Set<String> normalizedBillingSubmissions() {
        Set<String> raw = LexiconConfig.current().safetySet("subscriptionSubmitLabels");
        Set<String> out = new HashSet<>(raw.size() * 2);
        for (String item : raw) {
            if (item == null || item.isEmpty()) continue;
            out.add(item);
            String stripped = BILLING_SEPARATORS.matcher(item).replaceAll("");
            if (!stripped.isEmpty()) out.add(stripped);
        }
        return java.util.Collections.unmodifiableSet(out);
    }
    private static final String PRICE_NUMBER = "[0-9]+(?:[.,][0-9]+)*";
    private static final String PRICE_UNIT = "(?:[a-z]{2,3})?\\p{Sc}";
    private static final String PRICE_AMOUNT = "(?:" + PRICE_UNIT + "\\s*" + PRICE_NUMBER + "|" + PRICE_NUMBER + "\\s*" + PRICE_UNIT + ")";
    private static final java.util.regex.Pattern PRICED_SUBMISSION = java.util.regex.Pattern.compile(
            "(?:(?:buy|purchase|pay)(?:\\s+now)?(?:\\s+for)?\\s+" + PRICE_AMOUNT
                    + "|(?:使用|用|以)\\s*" + PRICE_AMOUNT + "\\s*(?:购买|購買|支付)"
                    + "|(?:购买|購買|支付)\\s*" + PRICE_AMOUNT + ")");

    static boolean billingEvidence(String value) {
        return !value.isEmpty() && (SpecialHandler.CURRENCY_PRICE.matcher(value).find() || BILLING_LABELS.contains(normalizeLabel(value))
                || pricedSubmission(value));
    }

    private static boolean pricedSubmission(String value) {
        return PRICED_SUBMISSION.matcher(value.trim().toLowerCase(Locale.ROOT)).matches();
    }

    static boolean submitsBilling(String value) {
        if (value.isEmpty()) return false;
        String label = value.toLowerCase(Locale.ROOT).replace("&amp;", "&");
        return BILLING_SUBMISSIONS.contains(BILLING_SEPARATORS.matcher(label).replaceAll(""))
                || pricedSubmission(label);
    }

    private SafetyActionPolicy() {}

    // Account-removal evidence also identifies confirmation dialogs.
    static boolean accountRemovalIntent(String value) {
        if (value == null || value.isEmpty()) return false;
        String compact = compactLetters(value);
        return !compact.isEmpty() && ACCOUNT_REMOVAL_MATCHER.containsIn(compact);
    }

    private static String compactLetters(String value) {
        StringBuilder sb = new StringBuilder(value.length());
        for (int i = 0, n = value.length(); i < n; ) {
            int cp = value.codePointAt(i);
            i += Character.charCount(cp);
            if (Character.isLetter(cp)) {
                sb.appendCodePoint(Character.toLowerCase(cp));
            }
        }
        return sb.toString();
    }

    private static final LexiconConfig.TermMatcher ACCOUNT_REMOVAL_MATCHER = LexiconConfig.current().safetyMatcher("accountRemoval");

    static boolean irreversibleWarning(String value) {
        if (value == null || value.isEmpty()) return false;
        return IRREVERSIBLE_WARNINGS_MATCHER.containsIn(normalizeLabel(value));
    }

    private static final LexiconConfig.TermMatcher IRREVERSIBLE_WARNINGS_MATCHER = LexiconConfig.current().safetyMatcher("irreversibleWarning");

    static boolean confirmsIrreversibleAction(String value) {
        return CONFIRM_IRREVERSIBLE.contains(normalizeLabel(value));
    }

    private static final Set<String> CONFIRM_IRREVERSIBLE = LexiconConfig.current().safetySet("confirmationLabels");

    static boolean blocksGenericAction(String text, String description, String resourceId) {
        String candidate = ((text == null ? "" : text) + " " +
                (description == null ? "" : description) + " " +
                resourceEntry(resourceId)).toLowerCase(Locale.ROOT);
        if (INSTALL_OR_DOWNLOAD_MATCHER.containsIn(candidate)) return true;
        return removalControl(text, description, resourceId) || verificationRequest(text) || verificationRequest(description);
    }

    private static final java.util.regex.Pattern CODE_REQUEST = java.util.regex.Pattern.compile(
            "(?i)(?:get|send|resend|request)\\s+(?:me\\s+)?(?:(?:a|an|the)\\s+)?(?:new\\s+)?"
            + "(?:(?:verification|security|sms|email|one[-\\s]time)\\s+code|otp|one[-\\s]time\\s+password)(?:\\s+again)?"
            + "|(?:send|resend)\\s+(?:the\\s+)?code(?:\\s+again)?"
            + "|(?:获取|獲取|请求|請求|发送|發送|重发|重發|重新(?:发送|發送|获取|獲取))\\s*"
            + "(?:短信|簡訊|短訊|手机|手機|邮箱|郵箱|邮件|郵件)?\\s*(?:验证码|驗證碼|校验码|校驗碼|动态码|動態碼)");

    static boolean verificationRequest(String label) {
        return label != null && !label.isEmpty() && CODE_REQUEST.matcher(label.trim()).matches();
    }

    private static final java.util.regex.Pattern REMOVE_WORD = java.util.regex.Pattern.compile(
            "(?:^|[^\\p{L}])(?:delete|remove)(?:$|[^\\p{L}])|删除|刪除|移除");
    private static final java.util.regex.Pattern ERASE_CHARACTER = java.util.regex.Pattern.compile(
            "(?:^|[^a-z])(?:backspace|back space|delete (?:previous |next |last )?(?:character|char)|forward delete)(?:$|[^a-z])|退格|删除(?:上一个|下一个|最后一个)?字符");
    private static final java.util.regex.Pattern CAMEL_BOUNDARY = java.util.regex.Pattern.compile("([a-z])([A-Z])");

    static boolean removalControl(String text, String description, String resourceId) {
        String entry = resourceEntry(resourceId == null ? "" : CAMEL_BOUNDARY.matcher(resourceId).replaceAll("$1_$2")).replace('_',' ');
        String[] evidence = {normalizeLabel(text), normalizeLabel(description), entry};
        boolean bareDelete = false, characterKey = false;
        for (String value : evidence) {
            if (accountRemovalIntent(value)) return true;
            if (ERASE_CHARACTER.matcher(value).find()) {
                characterKey = true;
                // A character key's identifier must not mask a different destructive label.
                value = ERASE_CHARACTER.matcher(value).replaceAll(" ");
            }
            if (!REMOVE_WORD.matcher(value).find()) continue;
            if ("delete".equals(value) || "删除".equals(value) || "刪除".equals(value)) {
                bareDelete = true;
            } else {
                return true;
            }
        }
        return bareDelete && !characterKey;
    }

    static String activitySimpleName(String activity) {
        String name = activity == null ? "" : activity.toLowerCase(Locale.ROOT).trim();
        int slash = name.lastIndexOf('/');
        if (slash >= 0) name = name.substring(slash + 1);
        while (name.startsWith(".")) name = name.substring(1);
        int dot = name.lastIndexOf('.');
        if (dot >= 0) name = name.substring(dot + 1);
        return name;
    }

    static String resourceEntry(String resourceId) {
        String value = resourceId == null ? "" : resourceId.toLowerCase(Locale.ROOT).trim();
        int slash = value.lastIndexOf('/');
        if (slash >= 0) return value.substring(slash + 1);
        int colon = value.lastIndexOf(':');
        if (colon >= 0) return value.substring(colon + 1);
        return value;
    }

    static boolean isLanguageSettingsActivity(String activity) {
        String name = activitySimpleName(activity);
        if (name.contains("launcher")) return false;
        return name.contains("language") || name.contains("locale");
    }

    static String normalizeLabel(String value) {
        if (value == null) return "";
        return value.toLowerCase(Locale.ROOT).trim().replaceAll("\\s+", " ");
    }

    /** Display-language controls stay out of exploration. Scene keywords cover Chinese and English only. */
    static boolean blocksLanguageSwitch(String text, String description, String resourceId) {
        if (isLanguageOptionLabel(text) || isLanguageOptionLabel(description)) return false;
        String label = normalizeLabel(text);
        String accessibleLabel = normalizeLabel(description);
        if (LANGUAGE_SETTING_LABELS.contains(label) || LANGUAGE_SETTING_LABELS.contains(accessibleLabel)) return true;
        if (!hasLanguageResource(resourceId)) return false;
        if (label.isEmpty() && accessibleLabel.isEmpty()) return true;
        String entry = resourceEntry(resourceId).replace("_", "");
        for (String name : LANGUAGE_RESOURCE_NAMES) {
            if (entry.equals(name)) return true;
            for (String qualifier : LANGUAGE_SETTING_QUALIFIERS) {
                if (entry.contains(qualifier + name) || entry.contains(name + qualifier)) return true;
            }
        }
        return false;
    }

    private static final String[] LANGUAGE_RESOURCE_NAMES = {"language", "locale", "lang", "i18n"};
    private static final String[] LANGUAGE_SETTING_QUALIFIERS = {
            "app", "system", "display", "change", "switch", "select", "pick", "setting", "preference"
    };

    static boolean blocksLanguagePageAction(String activity, String actionType, boolean scroll) {
        if (scroll || "back".equals(actionType)) return false;
        return isLanguageSettingsActivity(activity);
    }

    static boolean isLanguageOptionLabel(String value) {
        return LANGUAGE_OPTION_LABELS.contains(normalizeLabel(value));
    }

    static boolean isLanguagePickerConfirm(String value) {
        if (isForwardLabel(value)) return true;
        String label = normalizeLabel(value);
        return LANGUAGE_CONFIRM_LABELS.contains(label) || ONBOARDING_SKIP_MARKERS.contains(label);
    }

    static boolean isForwardLabel(String value) {
        return ONBOARDING_FORWARD_MARKERS.contains(normalizeLabel(value));
    }

    static boolean isBackControl(String text, String description, String resourceId) {
        String label = normalizeLabel(text);
        String accessibleLabel = normalizeLabel(description);
        if (label.isEmpty() && accessibleLabel.isEmpty()) return "back".equals(resourceEntry(resourceId));
        return isBackLabel(label) || isBackLabel(accessibleLabel);
    }

    private static boolean isBackLabel(String label) {
        return VISIBLE_BACK_LABELS.contains(label);
    }

    static boolean isStartupLanguageSurface(String activity) {
        String name = activitySimpleName(activity);
        if (activity != null && SpecialHandler.isSystemSettings(activity.split("/", 2)[0])) return false;
        if (name.contains("launcher")) return false;
        return !name.contains("setting") && !name.contains("language") && !name.contains("locale");
    }

    static boolean isLanguagePickerNeutral(String text, String description, String resourceId) {
        if (isBackControl(text, description, resourceId)) return true;
        if (normalizeLabel(text).isEmpty() && normalizeLabel(description).isEmpty()) return true;
        return LANGUAGE_SETTING_LABELS.contains(normalizeLabel(text))
                || LANGUAGE_SETTING_LABELS.contains(normalizeLabel(description))
                || isAppLanguagePrompt(text) || isAppLanguagePrompt(description);
    }

    static boolean isAppLanguagePrompt(String text) {
        switch (normalizeLabel(text)) {
            case "choose your app language": case "choose app language":
            case "select app language": case "select your app language":
            case "langue de l’application": case "langue de l'application": case "app-sprache":
            case "选择应用语言": case "選擇應用語言":
                return true;
            default: return false;
        }
    }

    static boolean unrelatedPickerHeading(String text) {
        String label = normalizeLabel(text);
        return !label.isEmpty() && !isLanguageOptionLabel(label) && !LANGUAGE_SETTING_LABELS.contains(label)
                && !isAppLanguagePrompt(label) && !isLanguagePickerConfirm(label)
                && !(label.equals("welcome") || label.equals("bienvenue") || label.equals("欢迎") || label.equals("choose language") || label.equals("choose your language"));
    }

    static boolean hasLanguageResource(String resourceId) {
        String entry = resourceEntry(resourceId);
        return entry.contains("language") || entry.contains("locale") || entry.contains("i18n")
                || entry.contains("lang_") || entry.contains("_lang") || "lang".equals(entry);
    }

    static int[] languagePageCensus(java.util.List<String[]> taps) {
        int options = 0;
        int other = 0;
        if (taps != null) {
            for (String[] tap : taps) {
                if (tap == null) continue;
                String tapText = tap.length > 0 && tap[0] != null ? tap[0] : "";
                String tapDescription = tap.length > 1 && tap[1] != null ? tap[1] : "";
                String tapResource = tap.length > 2 && tap[2] != null ? tap[2] : "";
                if (isLanguageOptionLabel(tapText) || isLanguageOptionLabel(tapDescription)) {
                    options++;
                    continue;
                }
                if (isLanguagePickerNeutral(tapText, tapDescription, tapResource) || isLanguagePickerConfirm(tapText) || isLanguagePickerConfirm(tapDescription)) continue;
                other++;
            }
        }
        return new int[] {options, other};
    }

    /** A language name whose resource entry is a language id stays blocked outside the selected startup choice. */
    static boolean blocksNamedLanguageResource(java.util.List<String[]> taps, String activity, String text, String description, String resourceId, boolean scroll, boolean back) {
        if (scroll || back || isBackControl(text, description, resourceId)) return false;
        if (!isLanguageOptionLabel(text) && !isLanguageOptionLabel(description)) return false;
        if (!hasLanguageResource(resourceId)) return false;
        return true;
    }

    static boolean isLanguagePickerPage(java.util.List<String[]> taps) {
        int[] census = languagePageCensus(taps);
        return census[0] >= 2 && census[1] == 0;
    }

    /**
     * A first-launch language page has at least two controls whose whole text is a language name.
     * Confirm and skip labels do not keep it ordinary. A real content control does.
     * Only the verified startup selector may choose or confirm a locale.
     * On a mixed page only the language names are blocked.
     */
    static boolean blocksLanguagePickerTap(java.util.List<String[]> taps, String activity, String text, String description, String resourceId, boolean scroll, boolean back) {
        if (scroll || back || isBackControl(text, description, resourceId)) return false;
        int[] census = languagePageCensus(taps);
        int options = census[0];
        int other = census[1];
        if (options < 2) return false;
        if (other == 0) {
            return true;
        }
        if (isStartupLanguageSurface(activity) && (isLanguagePickerConfirm(text) || isLanguagePickerConfirm(description))) return true;
        return isLanguageOptionLabel(text) || isLanguageOptionLabel(description);
    }

    static boolean isLanguageChoice(String activity, String text, String description) {
        String name = activitySimpleName(activity);
        if (!name.contains("setting") && !name.contains("language") && !name.contains("locale")) return false;
        return LANGUAGE_OPTION_LABELS.contains(normalizeLabel(text))
                || LANGUAGE_OPTION_LABELS.contains(normalizeLabel(description));
    }

    static void selfTest() {
        if (!isBackControl("返回", "", "demo:id/action") || !isBackControl("Toolbar", "Navigate up", "demo:id/action")
                || !isBackControl("", "", "demo:id/back"))
            throw new AssertionError("accessible navigation label or unlabeled back resource was missed");
        if (isBackControl("", "", "demo:id/navigation_iv") || isBackControl("", "", "demo:id/back_iv")
                || isBackControl("", "", "demo:id/background") || isBackControl("Open", "", "demo:id/back")
                || isBackControl("", "Settings", "demo:id/back"))
            throw new AssertionError("ambiguous resource or conflicting accessible label was treated as back");
        if (!blocksGenericAction("安装", "", "")) throw new AssertionError("Chinese install CTA was not blocked");
        if (!confirmsIrreversibleAction("Proceed") || !confirmsIrreversibleAction("Accept") || !confirmsIrreversibleAction("Agree"))
            throw new AssertionError("generic irreversible confirmation labels were not recognized");
        if (!blocksGenericAction("", "Download now", "")) throw new AssertionError("download CTA was not blocked");
        if (!blocksGenericAction("", "", "com.example:id/install_button")) throw new AssertionError("install resource was not blocked");
        if (blocksGenericAction("开始游戏", "", "com.example:id/play")) throw new AssertionError("ordinary game action was blocked");
        if (!blocksLanguageSwitch("Language", "", "com.example:id/item")) throw new AssertionError("language setting was explorable");
        if (!blocksLanguageSwitch("", "", "com.example:id/app_locale")) throw new AssertionError("locale resource was explorable");
        if (blocksLanguageSwitch("中文短剧", "", "com.example:id/title")) throw new AssertionError("ordinary title was treated as a language switch");
        if (blocksLanguageSwitch("语言学习", "", "com.example:id/course")) throw new AssertionError("lesson title was treated as a language switch");
        if (blocksLanguageSwitch("body language", "", "com.example:id/idiom")) throw new AssertionError("idiom was treated as a language switch");
        if (blocksLanguageSwitch("Open", "", "com.example.language:id/play")) throw new AssertionError("package name was treated as a language resource");
        if (blocksLanguageSwitch("中文", "", "com.example:id/title")) throw new AssertionError("language name was blocked outside settings");
        if (!isLanguageChoice("com.example/.SettingsActivity", "中文", "") || isLanguageChoice("com.example/.MainActivity", "中文", ""))
            throw new AssertionError("language name was not limited to settings pages");
        if (isLanguageChoice("com.example/.SettingsActivity", "中文短剧", "")) throw new AssertionError("settings title was treated as a language choice");
        if (!isLanguageSettingsActivity("com.example/.LanguageActivity") || isLanguageSettingsActivity("com.example.language/.MainActivity") || isLanguageSettingsActivity("com.example/.MainActivity"))
            throw new AssertionError("language settings activity was not recognized");
        if (!blocksLanguagePageAction("com.example/.LanguageActivity", "tap", false) || blocksLanguagePageAction("com.example/.LanguageActivity", "back", false) || blocksLanguagePageAction("com.example/.LanguageActivity", "tap", true) || blocksLanguagePageAction("com.example/.MainActivity", "tap", false))
            throw new AssertionError("language page still accepted an onboarding tap");
        java.util.List<String[]> launchPicker = java.util.Arrays.asList(
                new String[] {"中文", ""}, new String[] {"English", ""}, new String[] {"继续", ""});
        if (!blocksLanguagePickerTap(launchPicker, "com.example/.MainActivity", "English", "", "", false, false)
                || !blocksLanguagePickerTap(launchPicker, "com.example/.MainActivity", "中文", "", "", false, false)
                || !blocksLanguagePickerTap(launchPicker, "com.example/.MainActivity", "继续", "", "", false, false)
                || !blocksLanguagePickerTap(launchPicker, "com.example/.SettingsActivity", "English", "", "", false, false)
                || blocksLanguagePickerTap(launchPicker, "com.example/.MainActivity", "", "", "", true, false))
            throw new AssertionError("unverified picker exposed a locale or confirmation");
        if (blocksLanguageSwitch("English", "", "com.example:id/language_en"))
            throw new AssertionError("startup language name was hidden by its resource");
        if (!blocksNamedLanguageResource(java.util.Arrays.asList(new String[] {"中文", "", "com.example:id/app_language"}, new String[] {"Play", ""}), "com.example/.MainActivity", "中文", "", "com.example:id/app_language", false, false))
            throw new AssertionError("settings language value was tappable from its resource");
        if (!blocksNamedLanguageResource(launchPicker, "com.example/.MainActivity", "English", "", "com.example:id/language_en", false, false))
            throw new AssertionError("unverified language resource was allowed");
        java.util.List<String[]> mixed = java.util.Arrays.asList(
                new String[] {"中文", ""}, new String[] {"English", ""}, new String[] {"Play", ""});
        if (!blocksLanguagePickerTap(mixed, "com.example/.MainActivity", "English", "", "", false, false) || blocksLanguagePickerTap(mixed, "com.example/.MainActivity", "Play", "", "", false, false))
            throw new AssertionError("content page with language names blocked an ordinary control");
        java.util.List<String[]> single = java.util.Arrays.asList(new String[] {"中文", ""}, new String[] {"Play", ""});
        if (blocksLanguagePickerTap(single, "com.example/.MainActivity", "中文", "", "", false, false))
            throw new AssertionError("one language name blocked an ordinary page");
        if (!submitsBilling("Trial & Subscribe") || !submitsBilling("试用&订阅") || !submitsBilling("One-Time Purchase"))
            throw new AssertionError("billing submission with punctuation was not normalized");
        System.out.println("SafetyActionPolicy self-test passed");
    }
}
