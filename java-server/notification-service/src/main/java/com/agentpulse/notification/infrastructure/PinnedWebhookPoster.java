package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Ports.PortException;

import javax.net.ssl.SNIHostName;
import javax.net.ssl.SSLParameters;
import javax.net.ssl.SSLSocket;
import javax.net.ssl.SSLSocketFactory;
import java.io.BufferedInputStream;
import java.io.EOFException;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.Inet6Address;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ProtocolException;
import java.net.Proxy;
import java.net.Socket;
import java.net.SocketTimeoutException;
import java.net.URI;
import java.net.UnknownHostException;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Posts JSON to a webhook URL and connects only to an address that passed the private-address check. The JDK
 * HTTP client has no dial hook: it resolves the host again to connect, so a DNS answer that changes in between would
 * get past a check made before it. This class resolves the host once, checks every address, and tries them in order
 * until one accepts the TCP connection, as the Go dialer does. Nothing is tried after a connection is open, so the
 * body is never sent twice. TLS still checks the certificate against the host name.
 *
 * <p>It does one thing only: one HTTP/1.1 POST on its own connection, of which it reads the status. It never follows
 * a redirect and uses no proxy. The path of a webhook URL is its credential, so no error quotes the URL or keeps a
 * cause that might.
 */
public final class PinnedWebhookPoster {
    /** Finds the addresses of a host. */
    public interface Resolver {
        InetAddress[] resolve(String host) throws UnknownHostException;
    }

    /** Opens a TCP connection to one address. An implementation that throws must close the socket that it opened. */
    public interface Connector {
        Socket connect(InetSocketAddress address, int timeoutMillis) throws IOException;
    }

    private static final int HTTP_PORT = 80;
    private static final int HTTPS_PORT = 443;
    private static final int MAX_PORT = 65_535;
    /** The least time one address gets to connect, if that much is left. The Go dialer has the same value. */
    private static final Duration MIN_CONNECT_SHARE = Duration.ofSeconds(2);
    /** The most this class reads of a reply: the status line, after any interim (1xx) replies. */
    private static final int MAX_REPLY_BYTES = 16 * 1024;
    private static final int SWITCHING_PROTOCOLS = 101;
    /** The name the JDK client sends. A receiver behind a firewall may refuse a request with no name. */
    private static final String USER_AGENT = "Java-http-client/" + System.getProperty("java.version");
    private static final Pattern STATUS_LINE = Pattern.compile("HTTP/1\\.[01] (\\d{3})(?: .*)?");
    private static final Pattern IPV4_LITERAL = Pattern.compile("[0-9.]+");

    private final boolean blockPrivate;
    private final Duration timeout;
    private final Resolver resolver;
    private final Connector connector;
    private final SSLSocketFactory tls;

    /** A poster that uses the system resolver and the default TLS trust. */
    public PinnedWebhookPoster(boolean blockPrivate, Duration timeout) {
        this(blockPrivate, timeout, InetAddress::getAllByName, PinnedWebhookPoster::open,
                (SSLSocketFactory) SSLSocketFactory.getDefault());
    }

    public PinnedWebhookPoster(boolean blockPrivate, Duration timeout, Resolver resolver, Connector connector,
                               SSLSocketFactory tls) {
        this.blockPrivate = blockPrivate;
        this.timeout = timeout;
        this.resolver = resolver;
        this.connector = connector;
        this.tls = tls;
    }

    /**
     * Posts {@code json} to {@code url}. It returns only for a 2xx reply. The timeout covers every connection try, the
     * TLS handshake, the request and the status, however slowly the other side answers.
     *
     * @throws PortException if the URL, the address or the exchange is not acceptable
     */
    public void post(String url, String json) {
        Target target = Target.parse(url);
        InetAddress[] addresses = checkedAddresses(target.host());
        long end = System.nanoTime() + timeout.toNanos();
        int status;
        try (Socket socket = connect(addresses, target.port(), end)) {
            status = exchange(socket, target, json.getBytes(StandardCharsets.UTF_8), end);
        } catch (IOException e) {
            throw new PortException("post webhook: " + e.getClass().getSimpleName(), null);
        }
        if (status / 100 != 2) {
            throw new PortException("webhook returned status " + status, null);
        }
    }

    /** Resolves the host once. With blocking on, one address that is not public refuses the host. */
    private InetAddress[] checkedAddresses(String host) {
        InetAddress[] addresses;
        try {
            addresses = resolver.resolve(host);
        } catch (UnknownHostException e) {
            throw new PortException("webhook host cannot be resolved", null);
        }
        if (addresses.length == 0) {
            throw new PortException("webhook host cannot be resolved", null);
        }
        if (blockPrivate) {
            for (InetAddress a : addresses) {
                if (blocked(a)) {
                    throw new PortException("webhook target resolves to a blocked address", null);
                }
            }
        }
        return addresses;
    }

    /**
     * The first connection that one of the addresses accepts. Each try gets an equal part of the time that is left, so
     * a silent address does not use all of it. The error of the first address is the one reported.
     */
    private Socket connect(InetAddress[] addresses, int port, long end) throws IOException {
        IOException first = null;
        for (int i = 0; i < addresses.length; i++) {
            long left = end - System.nanoTime();
            if (left <= 0) {
                break;
            }
            long share = Math.max(left / (addresses.length - i), Math.min(left, MIN_CONNECT_SHARE.toNanos()));
            try {
                // Never 0: a socket reads that as no limit.
                int millis = Math.toIntExact(Math.max(1, TimeUnit.NANOSECONDS.toMillis(share)));
                return connector.connect(new InetSocketAddress(addresses[i], port), millis);
            } catch (IOException e) {
                if (first == null) {
                    first = e;
                }
            }
        }
        throw first != null ? first : new SocketTimeoutException("webhook deadline passed");
    }

    /** The addresses the Go service refuses, and the old IPv6 site-local range. */
    static boolean blocked(InetAddress a) {
        // Java's "site local" does not include the IPv6 unique local range, fc00::/7.
        boolean uniqueLocal = a instanceof Inet6Address && (a.getAddress()[0] & 0xfe) == 0xfc;
        return uniqueLocal || a.isLoopbackAddress() || a.isSiteLocalAddress() || a.isLinkLocalAddress()
                || a.isAnyLocalAddress() || a.isMulticastAddress();
    }

    private static Socket open(InetSocketAddress address, int timeoutMillis) throws IOException {
        Socket socket = new Socket(Proxy.NO_PROXY);
        try {
            socket.connect(address, timeoutMillis);
            return socket;
        } catch (IOException e) {
            socket.close();
            throw e;
        }
    }

    private int exchange(Socket socket, Target target, byte[] body, long end) throws IOException {
        // A read timeout restarts with every byte and does not cover writes, so the deadline closes the socket.
        CompletableFuture<Void> deadline = new CompletableFuture<Void>()
                .orTimeout(Math.max(1, end - System.nanoTime()), TimeUnit.NANOSECONDS);
        deadline.whenComplete((done, expired) -> {
            if (expired != null) {
                close(socket);
            }
        });
        try {
            // The TLS socket is not closed by itself: that can wait for the other side, after its answer is in.
            // Closing the socket under it, as the caller does, is enough for a connection that is used once.
            Socket channel = target.secure() ? secure(socket, target) : socket;
            OutputStream out = channel.getOutputStream();
            out.write(target.head(body.length));
            out.write(body);
            out.flush();
            return status(new BufferedInputStream(channel.getInputStream()));
        } catch (IOException e) {
            if (deadline.isCompletedExceptionally()) {
                throw new SocketTimeoutException("webhook deadline passed");
            }
            throw e;
        } finally {
            deadline.complete(null);
        }
    }

    /** TLS over the connected socket, with the certificate checked against the host name, not the address. */
    private SSLSocket secure(Socket socket, Target target) throws IOException {
        String name = target.tlsName();
        SSLSocket secured = (SSLSocket) tls.createSocket(socket, name, target.port(), true);
        SSLParameters parameters = secured.getSSLParameters();
        parameters.setEndpointIdentificationAlgorithm("HTTPS");
        if (name.indexOf(':') < 0 && !IPV4_LITERAL.matcher(name).matches()) {
            parameters.setServerNames(List.of(new SNIHostName(name)));
        }
        secured.setSSLParameters(parameters);
        secured.startHandshake();
        return secured;
    }

    /** The status of the final reply. Interim replies, such as 100 Continue, are passed over. */
    private static int status(InputStream in) throws IOException {
        int[] left = {MAX_REPLY_BYTES};
        while (true) {
            Matcher m = STATUS_LINE.matcher(line(in, left));
            if (!m.matches()) {
                throw new ProtocolException("not an HTTP reply");
            }
            int status = Integer.parseInt(m.group(1));
            if (status >= 200 || status == SWITCHING_PROTOCOLS) {
                return status;
            }
            while (!line(in, left).isEmpty()) {
                // The headers of an interim reply.
            }
        }
    }

    private static String line(InputStream in, int[] left) throws IOException {
        StringBuilder line = new StringBuilder();
        for (int b = in.read(); b != '\n'; b = in.read()) {
            if (b < 0) {
                throw new EOFException("reply ended early");
            }
            if (--left[0] < 0) {
                throw new ProtocolException("reply too long");
            }
            if (b != '\r') {
                line.append((char) b);
            }
        }
        return line.toString();
    }

    private static void close(Socket socket) {
        try {
            socket.close();
        } catch (IOException ignored) {
            // The exchange fails on its own if the socket is already unusable.
        }
    }

    /** The parts of a webhook URL that the request needs. Every part is ASCII with no space or line break. */
    private record Target(boolean secure, String host, int port, String authority, String path) {
        static Target parse(String url) {
            URI uri;
            try {
                uri = URI.create(URI.create(url).toASCIIString());
            } catch (IllegalArgumentException e) {
                throw invalid();
            }
            boolean secure = "https".equalsIgnoreCase(uri.getScheme());
            String host = uri.getHost();
            if (!(secure || "http".equalsIgnoreCase(uri.getScheme())) || host == null || uri.getPort() > MAX_PORT) {
                throw invalid();
            }
            int standard = secure ? HTTPS_PORT : HTTP_PORT;
            int port = uri.getPort() < 0 ? standard : uri.getPort();
            String path = uri.getRawPath() == null || uri.getRawPath().isEmpty() ? "/" : uri.getRawPath();
            if (uri.getRawQuery() != null) {
                path += "?" + uri.getRawQuery();
            }
            return new Target(secure, host, port, port == standard ? host : host + ":" + port, path);
        }

        private static PortException invalid() {
            return new PortException("build webhook request: invalid URL", null);
        }

        /** The host as a certificate names it: no brackets around an IPv6 address, no final dot. */
        String tlsName() {
            if (host.startsWith("[")) {
                return host.substring(1, host.length() - 1);
            }
            return host.endsWith(".") ? host.substring(0, host.length() - 1) : host;
        }

        byte[] head(int length) {
            return ("POST " + path + " HTTP/1.1\r\n"
                    + "Host: " + authority + "\r\n"
                    + "User-Agent: " + USER_AGENT + "\r\n"
                    + "Content-Type: application/json\r\n"
                    + "Content-Length: " + length + "\r\n"
                    + "Connection: close\r\n\r\n").getBytes(StandardCharsets.US_ASCII);
        }
    }
}
