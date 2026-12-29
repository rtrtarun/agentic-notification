package com.agentpulse.notification.interfaces;

import com.agentpulse.notification.infrastructure.IpRange;

import java.util.ArrayList;
import java.util.List;
import java.util.regex.Pattern;

/**
 * The one rule for the client address (milestone 45c, finding F11). {@code resolveClientAddress} in Go has the
 * same rule. {@code docs/contract/fixtures/client-address.json} tests the two.
 *
 * <p>If the peer is not trusted, the answer is the peer. The header has no effect. If the peer is trusted, the
 * method reads the entries of all X-Forwarded-For lines from right to left. It skips trusted entries. The first
 * entry that is not trusted is the answer. An entry that is not an IP address stops the search, and the answer is
 * the peer. If all entries are trusted, the answer is the leftmost entry.
 */
final class ClientAddress {
    private static final Pattern PORT = Pattern.compile(":[0-9]{1,5}");
    private static final int MAX_PORT = 65535;
    private static final int V6_GROUPS = 8;

    /** The address. {@code forwarded} is true if the address came from the header. */
    record Resolved(String address, boolean forwarded) {}

    private ClientAddress() {
    }

    static Resolved resolve(String peer, List<String> lines, List<IpRange> trusted) {
        Resolved connection = new Resolved(peer, false);
        if (lines == null || lines.isEmpty()) {
            return connection;
        }
        int zone = peer.indexOf('%');
        byte[] peerBytes = IpRange.address(zone < 0 ? peer : peer.substring(0, zone));
        if (peerBytes == null || !trusted(peerBytes, trusted)) {
            return connection;
        }
        String[] entries = String.join(",", lines).split(",", -1);
        byte[] leftmost = null;
        for (int i = entries.length - 1; i >= 0; i--) {
            byte[] address = forwardedAddress(entries[i]);
            if (address == null) {
                return connection;
            }
            if (!trusted(address, trusted)) {
                return new Resolved(format(address), true);
            }
            leftmost = address;
        }
        return new Resolved(format(leftmost), true);
    }

    private static boolean trusted(byte[] address, List<IpRange> ranges) {
        return ranges.stream().anyMatch(r -> r.contains(address));
    }

    /** Reads one header entry: "a.b.c.d", "a.b.c.d:port", "v6", "[v6]" or "[v6]:port". The result is null for other text. */
    private static byte[] forwardedAddress(String entry) {
        int from = 0;
        int to = entry.length();
        while (from < to && blank(entry.charAt(from))) {
            from++;
        }
        while (to > from && blank(entry.charAt(to - 1))) {
            to--;
        }
        String host = entry.substring(from, to);
        if (host.startsWith("[")) {
            int close = host.indexOf(']');
            if (close < 0) {
                return null;
            }
            String inner = host.substring(1, close);
            String rest = host.substring(close + 1);
            if (inner.indexOf(':') < 0 || !rest.isEmpty() && !validPortSuffix(rest)) {
                return null;
            }
            return IpRange.address(inner);
        }
        int colon = host.indexOf(':');
        if (colon >= 0 && colon == host.lastIndexOf(':')) {
            if (!validPortSuffix(host.substring(colon))) {
                return null;
            }
            host = host.substring(0, colon);
        }
        return IpRange.address(host);
    }

    private static boolean blank(char c) {
        return c == ' ' || c == '\t';
    }

    private static boolean validPortSuffix(String s) {
        return PORT.matcher(s).matches() && Integer.parseInt(s.substring(1)) <= MAX_PORT;
    }

    /** Writes IPv4 with dots. Writes IPv6 in the short form of RFC 5952, as Go does. */
    private static String format(byte[] address) {
        if (address.length == 4) {
            return (address[0] & 0xff) + "." + (address[1] & 0xff) + "." + (address[2] & 0xff) + "." + (address[3] & 0xff);
        }
        int[] groups = new int[V6_GROUPS];
        for (int i = 0; i < V6_GROUPS; i++) {
            groups[i] = (address[2 * i] & 0xff) << 8 | address[2 * i + 1] & 0xff;
        }
        // "::" replaces the longest run of two or more zero groups. If two runs have the same length, use the first.
        int start = -1;
        int length = 1;
        for (int i = 0; i < V6_GROUPS; i++) {
            int end = i;
            while (end < V6_GROUPS && groups[end] == 0) {
                end++;
            }
            if (end - i > length) {
                start = i;
                length = end - i;
            }
        }
        if (start < 0) {
            return hex(groups, 0, V6_GROUPS);
        }
        return hex(groups, 0, start) + "::" + hex(groups, start + length, V6_GROUPS);
    }

    private static String hex(int[] groups, int from, int to) {
        List<String> parts = new ArrayList<>();
        for (int i = from; i < to; i++) {
            parts.add(Integer.toHexString(groups[i]));
        }
        return String.join(":", parts);
    }
}
