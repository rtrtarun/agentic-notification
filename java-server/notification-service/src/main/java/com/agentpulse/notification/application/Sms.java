package com.agentpulse.notification.application;

import java.util.regex.Pattern;

/** The pure rules for text messages, the same as the Go service's {@code pkg/sms} and {@code SMSProvider}. */
public final class Sms {
    /** One alert is kept to a few segments; a text is a nudge, not a report. */
    public static final int MAX_CHARS = 320;
    private static final Pattern E164 = Pattern.compile("\\+[1-9][0-9]{6,14}");
    private static final int MIN_MASKABLE = 6;

    private Sms() {}

    /** Whether {@code s} is an E.164 phone number such as +14155550100. */
    public static boolean validNumber(String s) {
        return s != null && E164.matcher(s).matches();
    }

    /** Keeps the country prefix and the last two digits: {@code +14155550100} becomes {@code +14*******00}. */
    public static String mask(String s) {
        if (s == null || s.length() < MIN_MASKABLE) {
            return "***";
        }
        return s.substring(0, 3) + "*".repeat(s.length() - 5) + s.substring(s.length() - 2);
    }

    /**
     * Folds the title and message onto one trimmed line and cuts it to {@link #MAX_CHARS} code points, the last
     * being an ellipsis. It cuts by code point, as Go cuts by rune, so an emoji is never split.
     */
    public static String text(String title, String message) {
        String joined = title + ": " + message;
        StringBuilder out = new StringBuilder();
        boolean pendingSpace = false;
        for (int i = 0; i < joined.length(); ) {
            int cp = joined.codePointAt(i);
            i += Character.charCount(cp);
            if (isSpace(cp)) {
                pendingSpace = out.length() > 0;
                continue;
            }
            if (pendingSpace) {
                out.append(' ');
                pendingSpace = false;
            }
            out.appendCodePoint(cp);
        }
        String folded = out.toString();
        if (folded.codePointCount(0, folded.length()) <= MAX_CHARS) {
            return folded;
        }
        return folded.substring(0, folded.offsetByCodePoints(0, MAX_CHARS - 1)) + "…";
    }

    /** Go's {@code unicode.IsSpace}: the ASCII spaces, U+0085, U+00A0 and the Unicode space separators. */
    private static boolean isSpace(int cp) {
        return (cp >= 9 && cp <= 13) || cp == ' ' || cp == 0x85 || cp == 0xA0 || Character.isSpaceChar(cp);
    }
}
