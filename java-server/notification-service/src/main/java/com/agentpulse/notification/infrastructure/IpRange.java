package com.agentpulse.notification.infrastructure;

import java.util.ArrayList;
import java.util.List;
import java.util.regex.Pattern;

/**
 * A range of IP addresses, IPv4 or IPv6. This class also reads IP address text (milestone 45c). It accepts the
 * same text as {@code net/netip} in Go. It does not use DNS. {@code InetAddress.getByName} can use DNS.
 */
public final class IpRange {
    private static final Pattern OCTET = Pattern.compile("0|[1-9][0-9]{0,2}");
    private static final Pattern GROUP = Pattern.compile("[0-9a-fA-F]{1,4}");
    private static final Pattern PREFIX_LENGTH = Pattern.compile("0|[1-9][0-9]{0,2}");
    private static final int V4_BYTES = 4;
    private static final int V6_BYTES = 16;
    private static final int V6_GROUPS = 8;
    /** The index of the first 0xff byte in an IPv4-mapped address. */
    private static final int MAPPED_MARK = 10;

    private final byte[] network;
    private final int bits;

    private IpRange(byte[] network, int bits) {
        this.network = network;
        this.bits = bits;
    }

    /** True if the address is in this range. Give the address in the form that {@link #address} returns. */
    public boolean contains(byte[] address) {
        if (address.length != network.length) {
            return false;
        }
        for (int bit = 0; bit < bits; bit++) {
            int mask = 0x80 >>> (bit % 8);
            if ((address[bit / 8] & mask) != (network[bit / 8] & mask)) {
                return false;
            }
        }
        return true;
    }

    /**
     * Reads TRUSTED_PROXY. The value is a list with commas. Each entry is an address or a CIDR range. The method
     * ignores empty entries. An empty list trusts no proxy. It refuses a range of length 0, such as 0.0.0.0/0 or
     * ::/0, because such a range trusts every address. An error gives the position of the bad entry (the first
     * is 1). It does not give the text of the entry. The method refuses a zone and an IPv4-mapped IPv6 address.
     * Write an IPv4 proxy in IPv4 form.
     */
    static List<IpRange> parseList(String raw) {
        List<IpRange> out = new ArrayList<>();
        String[] entries = raw.split(",", -1);
        for (int i = 0; i < entries.length; i++) {
            String entry = entries[i].strip();
            if (entry.isEmpty()) {
                continue;
            }
            IpRange range = parse(entry);
            if (range == null) {
                throw new Config.InvalidConfigException(
                        "invalid TRUSTED_PROXY: entry " + (i + 1) + " is not an IP address or a CIDR range");
            }
            if (range.bits == 0) {
                throw new Config.InvalidConfigException("invalid TRUSTED_PROXY: entry " + (i + 1)
                        + " trusts every address; give the range of your proxy");
            }
            out.add(range);
        }
        return List.copyOf(out);
    }

    private static IpRange parse(String entry) {
        int slash = entry.indexOf('/');
        String text = slash < 0 ? entry : entry.substring(0, slash);
        byte[] address = literal(text);
        if (address == null || address.length == V6_BYTES && mapped(address)) {
            return null;
        }
        int width = address.length * 8;
        if (slash < 0) {
            return new IpRange(address, width);
        }
        String length = entry.substring(slash + 1);
        if (!PREFIX_LENGTH.matcher(length).matches() || Integer.parseInt(length) > width) {
            return null;
        }
        return new IpRange(address, Integer.parseInt(length));
    }

    /**
     * Gives the bytes of an IP address that has no zone: 4 bytes for IPv4, 16 bytes for IPv6. An IPv4-mapped IPv6
     * address gives 4 bytes. The result is null if the text is not an IP address.
     */
    public static byte[] address(String text) {
        byte[] out = literal(text);
        if (out != null && out.length == V6_BYTES && mapped(out)) {
            return new byte[] {out[12], out[13], out[14], out[15]};
        }
        return out;
    }

    private static boolean mapped(byte[] address) {
        for (int i = 0; i < MAPPED_MARK; i++) {
            if (address[i] != 0) {
                return false;
            }
        }
        return address[MAPPED_MARK] == (byte) 0xff && address[MAPPED_MARK + 1] == (byte) 0xff;
    }

    private static byte[] literal(String text) {
        return text.indexOf(':') < 0 ? v4(text) : v6(text);
    }

    private static byte[] v4(String text) {
        String[] parts = text.split("\\.", -1);
        if (parts.length != V4_BYTES) {
            return null;
        }
        byte[] out = new byte[V4_BYTES];
        for (int i = 0; i < V4_BYTES; i++) {
            if (!OCTET.matcher(parts[i]).matches() || Integer.parseInt(parts[i]) > 0xff) {
                return null;
            }
            out[i] = (byte) Integer.parseInt(parts[i]);
        }
        return out;
    }

    private static byte[] v6(String text) {
        String s = text;
        if (s.indexOf('.') >= 0) {
            // An IPv4 address at the end gives the last two groups.
            int colon = s.lastIndexOf(':');
            byte[] tail = v4(s.substring(colon + 1));
            if (tail == null) {
                return null;
            }
            s = s.substring(0, colon + 1) + Integer.toHexString((tail[0] & 0xff) << 8 | tail[1] & 0xff)
                    + ":" + Integer.toHexString((tail[2] & 0xff) << 8 | tail[3] & 0xff);
        }
        int gap = s.indexOf("::");
        List<Integer> head = groups(gap < 0 ? s : s.substring(0, gap));
        List<Integer> rest = gap < 0 ? List.of() : groups(s.substring(gap + 2));
        if (head == null || rest == null) {
            return null;
        }
        int count = head.size() + rest.size();
        if (gap < 0 ? count != V6_GROUPS : count >= V6_GROUPS) {
            return null;
        }
        byte[] out = new byte[V6_BYTES];
        for (int i = 0; i < head.size(); i++) {
            put(out, i, head.get(i));
        }
        for (int i = 0; i < rest.size(); i++) {
            put(out, V6_GROUPS - rest.size() + i, rest.get(i));
        }
        return out;
    }

    private static List<Integer> groups(String text) {
        List<Integer> out = new ArrayList<>();
        if (text.isEmpty()) {
            return out;
        }
        for (String group : text.split(":", -1)) {
            if (!GROUP.matcher(group).matches()) {
                return null;
            }
            out.add(Integer.parseInt(group, 16));
        }
        return out;
    }

    private static void put(byte[] out, int group, int value) {
        out[2 * group] = (byte) (value >>> 8);
        out[2 * group + 1] = (byte) value;
    }
}
