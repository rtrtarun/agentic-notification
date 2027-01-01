package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Ports.PortException;
import com.sun.net.httpserver.HttpsConfigurator;
import com.sun.net.httpserver.HttpsServer;
import org.junit.jupiter.api.Test;

import javax.net.ssl.ExtendedSSLSession;
import javax.net.ssl.KeyManagerFactory;
import javax.net.ssl.SNIHostName;
import javax.net.ssl.SSLContext;
import javax.net.ssl.SSLSocketFactory;
import javax.net.ssl.TrustManagerFactory;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.ConnectException;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.net.SocketTimeoutException;
import java.net.UnknownHostException;
import java.nio.charset.StandardCharsets;
import java.security.KeyStore;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTimeoutPreemptively;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** The webhook poster connects only to the address it checked. Every server here is a local fake. */
class PinnedWebhookPosterTest {
    private static final Duration TIMEOUT = Duration.ofSeconds(5);
    private static final String BODY = "{\"text\":\"héllo\"}";
    private static final String OK = "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n";

    private final List<InetSocketAddress> dialled = new CopyOnWriteArrayList<>();

    private static InetAddress ip(String literal) {
        try {
            return InetAddress.getByName(literal);
        } catch (UnknownHostException e) {
            throw new AssertionError(e);
        }
    }

    private static PinnedWebhookPoster.Resolver always(String... literals) {
        return host -> java.util.Arrays.stream(literals).map(PinnedWebhookPosterTest::ip).toArray(InetAddress[]::new);
    }

    /** Records the address the poster asked for, then connects to the fake server on loopback. */
    private PinnedWebhookPoster.Connector to(int port) {
        return (address, timeout) -> {
            dialled.add(address);
            Socket socket = new Socket();
            socket.connect(new InetSocketAddress("127.0.0.1", port), timeout);
            return socket;
        };
    }

    private PinnedWebhookPoster.Connector neverConnects() {
        return (address, timeout) -> {
            dialled.add(address);
            throw new IOException("no connection expected");
        };
    }

    private static SSLSocketFactory defaultTls() {
        return (SSLSocketFactory) SSLSocketFactory.getDefault();
    }

    private PinnedWebhookPoster poster(boolean blockPrivate, PinnedWebhookPoster.Resolver resolver,
                                       PinnedWebhookPoster.Connector connector) {
        return new PinnedWebhookPoster(blockPrivate, TIMEOUT, resolver, connector, defaultTls());
    }

    private static String failure(PinnedWebhookPoster poster, String url) {
        PortException e = assertThrows(PortException.class, () -> poster.post(url, BODY));
        assertNull(e.getCause(), "a cause can quote what the message leaves out");
        assertFalse(e.getMessage().contains("SECRETPATH"), e.getMessage());
        return e.getMessage();
    }

    // ---- the address check --------------------------------------------------------------------------------------

    @Test
    void anAddressThatIsNotPublicIsRefusedBeforeAnyConnection() {
        for (String address : List.of("127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.10", "169.254.169.254",
                "0.0.0.0", "224.0.0.1", "::1", "::", "fe80::1", "fec0::1", "fc00::1", "fd00:ec2::254", "ff02::1",
                "::ffff:127.0.0.1", "::ffff:10.0.0.1")) {
            PinnedWebhookPoster poster = poster(true, always(address), neverConnects());
            assertEquals("webhook target resolves to a blocked address",
                    failure(poster, "https://hooks.test/SECRETPATH"), address);
        }
        assertTrue(dialled.isEmpty(), "no connection is attempted");
    }

    @Test
    void oneBlockedAddressRefusesTheHost() {
        PinnedWebhookPoster poster = poster(true, always("203.0.113.10", "10.0.0.1"), neverConnects());
        assertTrue(failure(poster, "https://hooks.test/x").contains("blocked address"));
        assertTrue(dialled.isEmpty());
    }

    @Test
    void publicAddressesAreNotBlocked() {
        for (String address : List.of("203.0.113.10", "8.8.8.8", "2001:db8::1", "fbff::1")) {
            assertFalse(PinnedWebhookPoster.blocked(ip(address)), address);
        }
    }

    @Test
    void aDnsAnswerThatChangesAfterTheCheckIsNeverUsed() throws Exception {
        try (Fake fake = new Fake(OK)) {
            AtomicInteger lookups = new AtomicInteger();
            PinnedWebhookPoster.Resolver rebinding = host -> new InetAddress[] {
                    ip(lookups.getAndIncrement() == 0 ? "203.0.113.10" : "127.0.0.1")};

            poster(true, rebinding, to(fake.port())).post("http://hooks.test/x", BODY);

            assertEquals(1, lookups.get(), "resolved exactly once");
            assertEquals(List.of(new InetSocketAddress(ip("203.0.113.10"), 80)), dialled);
        }
    }

    @Test
    void aHostThatCannotBeResolvedIsRefused() {
        PinnedWebhookPoster.Resolver unknown = host -> {
            throw new UnknownHostException(host);
        };
        assertEquals("webhook host cannot be resolved",
                failure(poster(true, unknown, neverConnects()), "https://hooks.test/SECRETPATH"));
        assertEquals("webhook host cannot be resolved",
                failure(poster(true, host -> new InetAddress[0], neverConnects()), "https://hooks.test/x"));
        assertTrue(dialled.isEmpty());
    }

    @Test
    void aUrlThatIsNotAWebHookAddressIsRefused() {
        PinnedWebhookPoster poster = poster(false, always("127.0.0.1"), neverConnects());
        for (String url : List.of("ftp://hooks.test/SECRETPATH", "/SECRETPATH", "http:SECRETPATH",
                "http://hooks.test/a b/SECRETPATH", "http://hooks.test/x\r\nSECRETPATH",
                "http://hooks.test:70000/SECRETPATH")) {
            assertEquals("build webhook request: invalid URL", failure(poster, url), url);
        }
        assertTrue(dialled.isEmpty());
    }

    // ---- more than one address (H11) ----------------------------------------------------------------------------

    /** Records each try. The first address fails to connect; each other address reaches the fake server. */
    private PinnedWebhookPoster.Connector firstFails(IOException failure, int port, List<Integer> timeouts) {
        return (address, timeout) -> {
            timeouts.add(timeout);
            if (timeouts.size() == 1) {
                dialled.add(address);
                throw failure;
            }
            return to(port).connect(address, timeout);
        };
    }

    @Test
    void anAddressThatRefusesTheConnectionPassesToTheNextOne() throws Exception {
        for (IOException failure : List.of(new ConnectException("refused"), new SocketTimeoutException("connect"))) {
            try (Fake fake = new Fake(OK)) {
                dialled.clear();
                List<Integer> timeouts = new ArrayList<>();
                poster(true, always("203.0.113.10", "203.0.113.11"), firstFails(failure, fake.port(), timeouts))
                        .post("http://hooks.test/x", BODY);

                assertEquals(List.of(new InetSocketAddress(ip("203.0.113.10"), 80),
                        new InetSocketAddress(ip("203.0.113.11"), 80)), dialled, failure.toString());
                assertEquals(1, fake.requests.size(), "the body is sent one time");
                // The Go rule: each address gets an equal share of the time that is left.
                assertEquals(TIMEOUT.toMillis() / 2, timeouts.get(0), 100);
                assertEquals(TIMEOUT.toMillis(), timeouts.get(1), 100);
            }
        }
    }

    @Test
    void theShareOfOneAddressIsNotLessThanTwoSeconds() {
        List<Integer> timeouts = new ArrayList<>();
        PinnedWebhookPoster.Connector refuses = (address, timeout) -> {
            timeouts.add(timeout);
            throw new ConnectException("refused");
        };
        assertEquals("post webhook: ConnectException", failure(poster(false,
                always("203.0.113.1", "203.0.113.2", "203.0.113.3", "203.0.113.4"), refuses), "http://hooks.test/x"));
        assertEquals(4, timeouts.size(), "each address gets one try");
        assertEquals(2000, timeouts.get(0), 100);
    }

    @Test
    void noAddressIsTriedAfterTheTimeLimitEnds() {
        PinnedWebhookPoster.Connector slow = (address, timeout) -> {
            dialled.add(address);
            pause(timeout + 20L);
            throw new SocketTimeoutException("connect");
        };
        PinnedWebhookPoster poster = new PinnedWebhookPoster(false, Duration.ofMillis(200),
                always("203.0.113.10", "203.0.113.11"), slow, defaultTls());
        assertEquals("post webhook: SocketTimeoutException", failure(poster, "http://hooks.test/SECRETPATH"));
        assertEquals(1, dialled.size());
    }

    @Test
    void afterAConnectionNoOtherAddressIsTried() throws Exception {
        // A reply that is not HTTP, and a bad status.
        for (String reply : List.of("SSH-2.0-x\r\n", "HTTP/1.1 500 No\r\n\r\n")) {
            try (Fake fake = new Fake(reply)) {
                dialled.clear();
                failure(poster(false, always("203.0.113.10", "203.0.113.11"), to(fake.port())),
                        "http://hooks.test/SECRETPATH");
                assertEquals(1, dialled.size(), reply);
            }
        }
    }

    @Test
    void afterAFailedTlsHandshakeNoOtherAddressIsTried() throws Exception {
        // The server speaks plain text at once, so the TLS client fails without a wait for the time limit.
        try (ServerSocket server = new ServerSocket(0, 1, ip("127.0.0.1"))) {
            Thread thread = new Thread(() -> {
                try (Socket s = server.accept()) {
                    s.getOutputStream().write(OK.getBytes(StandardCharsets.US_ASCII));
                    s.getInputStream().readAllBytes();
                } catch (IOException ignored) {
                    // The poster hung up.
                }
            });
            thread.setDaemon(true);
            thread.start();
            dialled.clear();
            assertEquals("post webhook: SSLException",
                    failure(poster(false, always("203.0.113.10", "203.0.113.11"), to(server.getLocalPort())),
                            "https://hooks.test/SECRETPATH"));
            assertEquals(1, dialled.size());
        }
    }

    @Test
    void aSlowConnectLeavesOnlyTheRestOfTheBudgetForTheExchange() throws Exception {
        // The backlog completes the connection, and nothing ever accepts it.
        try (ServerSocket server = new ServerSocket(0, 1, ip("127.0.0.1"))) {
            PinnedWebhookPoster.Connector slowThenSilent = (address, timeout) -> {
                if (dialled.isEmpty()) {
                    dialled.add(address);
                    pause(1500);
                    throw new SocketTimeoutException("connect");
                }
                return to(server.getLocalPort()).connect(address, timeout);
            };
            PinnedWebhookPoster poster = new PinnedWebhookPoster(false, Duration.ofSeconds(2),
                    always("203.0.113.10", "203.0.113.11"), slowThenSilent, defaultTls());
            long start = System.nanoTime();
            assertEquals("post webhook: SocketTimeoutException", failure(poster, "http://hooks.test/SECRETPATH"));
            Duration took = Duration.ofNanos(System.nanoTime() - start);
            assertTrue(took.compareTo(Duration.ofSeconds(3)) < 0, took.toString());
            assertEquals(2, dialled.size());
        }
    }

    @Test
    void silentAddressesTogetherStayInsideTheTimeout() {
        PinnedWebhookPoster.Connector silent = (address, timeout) -> {
            dialled.add(address);
            pause(timeout);
            throw new SocketTimeoutException("connect");
        };
        PinnedWebhookPoster poster = new PinnedWebhookPoster(false, Duration.ofSeconds(6),
                always("203.0.113.10", "203.0.113.11", "203.0.113.12"), silent, defaultTls());
        long start = System.nanoTime();
        assertEquals("post webhook: SocketTimeoutException", failure(poster, "http://hooks.test/SECRETPATH"));
        Duration took = Duration.ofNanos(System.nanoTime() - start);
        assertTrue(took.compareTo(Duration.ofSeconds(7)) < 0, took.toString());
        assertEquals(3, dialled.size());
    }

    private static void pause(long millis) {
        try {
            Thread.sleep(millis);
        } catch (InterruptedException e) {
            throw new AssertionError(e);
        }
    }

    // ---- the request and the reply ------------------------------------------------------------------------------

    @Test
    void theRequestCarriesTheHostNameThePathAndTheBody() throws Exception {
        try (Fake fake = new Fake(OK)) {
            poster(false, always("127.0.0.1"), to(fake.port()))
                    .post("http://user:pw@hooks.test:8099/services/é?k=v#frag", BODY);

            assertEquals(List.of("POST /services/%C3%A9?k=v HTTP/1.1\r\n"
                    + "Host: hooks.test:8099\r\n"
                    + "User-Agent: Java-http-client/" + System.getProperty("java.version") + "\r\n"
                    + "Content-Type: application/json\r\n"
                    + "Content-Length: " + BODY.getBytes(StandardCharsets.UTF_8).length + "\r\n"
                    + "Connection: close\r\n\r\n" + BODY), fake.requests);
            assertEquals(8099, dialled.get(0).getPort());
        }
    }

    @Test
    void theStandardPortIsLeftOutOfTheHostHeader() throws Exception {
        try (Fake fake = new Fake("HTTP/1.0 204 No Content\r\n\r\n")) {
            poster(false, always("127.0.0.1"), to(fake.port())).post("http://hooks.test", BODY);
            assertTrue(fake.requests.get(0).startsWith("POST / HTTP/1.1\r\nHost: hooks.test\r\n"));
        }
    }

    @Test
    void onlyATwoHundredIsSuccessAndARedirectIsNeverFollowed() throws Exception {
        for (String status : List.of("500 Server Error", "302 Found", "101 Switching Protocols")) {
            try (Fake fake = new Fake("HTTP/1.1 " + status + "\r\nLocation: http://hooks.test/other\r\n\r\n")) {
                assertEquals("webhook returned status " + status.substring(0, 3),
                        failure(poster(false, always("127.0.0.1"), to(fake.port())), "http://hooks.test/SECRETPATH"));
                assertEquals(1, fake.requests.size());
            }
        }
    }

    @Test
    void anInterimReplyIsNotTheAnswer() throws Exception {
        try (Fake fake = new Fake("HTTP/1.1 103 Early Hints\r\nLink: </a>\r\n\r\n" + OK)) {
            poster(false, always("127.0.0.1"), to(fake.port())).post("http://hooks.test/x", BODY);
        }
    }

    @Test
    void aReplyThatIsNotHttpOrEndsEarlyOrNeverEndsFails() throws Exception {
        for (var reply : List.of(List.of("SSH-2.0-x\r\n", "ProtocolException"), List.of("HTTP/1.1 200", "EOFException"),
                List.of("x".repeat(20_000), "ProtocolException"))) {
            try (Fake fake = new Fake(reply.get(0))) {
                assertEquals("post webhook: " + reply.get(1),
                        failure(poster(false, always("127.0.0.1"), to(fake.port())), "http://hooks.test/SECRETPATH"));
            }
        }
    }

    @Test
    void aSilentOrTricklingServerFailsWithinTheTimeout() throws Exception {
        for (boolean trickle : List.of(false, true)) {
            try (ServerSocket server = new ServerSocket(0, 1, ip("127.0.0.1"))) {
                Thread thread = new Thread(() -> {
                    try (Socket s = server.accept()) {
                        for (int i = 0; i < 100; i++) {
                            if (trickle) {
                                s.getOutputStream().write('H');
                            }
                            Thread.sleep(50);
                        }
                    } catch (IOException | InterruptedException ignored) {
                        // The poster hung up.
                    }
                });
                thread.setDaemon(true);
                thread.start();
                PinnedWebhookPoster poster = new PinnedWebhookPoster(false, Duration.ofMillis(300),
                        always("127.0.0.1"), to(server.getLocalPort()), defaultTls());
                long start = System.nanoTime();
                assertEquals("post webhook: SocketTimeoutException", failure(poster, "http://hooks.test/SECRETPATH"));
                assertTrue(Duration.ofNanos(System.nanoTime() - start).compareTo(Duration.ofSeconds(3)) < 0);
                thread.interrupt();
            }
        }
    }

    @Test
    void aStalledTlsHandshakeFailsWithinTheTimeout() throws Exception {
        assertFailsOnDeadline("https://hooks.test/SECRETPATH", BODY);
    }

    @Test
    void aBlockedWriteFailsWithinTheTimeout() throws Exception {
        // Far more than the socket buffers hold, so the write waits for a reader that never comes.
        assertFailsOnDeadline("http://hooks.test/SECRETPATH", "x".repeat(32 * 1024 * 1024));
    }

    /** The server accepts the connection, then neither reads nor writes. */
    private void assertFailsOnDeadline(String url, String body) throws IOException {
        // The backlog completes the connection, and nothing ever accepts it.
        try (ServerSocket server = new ServerSocket(0, 1, ip("127.0.0.1"))) {
            PinnedWebhookPoster poster = new PinnedWebhookPoster(false, Duration.ofMillis(500),
                    always("127.0.0.1"), to(server.getLocalPort()), defaultTls());
            PortException e = assertTimeoutPreemptively(Duration.ofSeconds(5),
                    () -> assertThrows(PortException.class, () -> poster.post(url, body)));
            assertEquals("post webhook: SocketTimeoutException", e.getMessage());
        }
    }

    @Test
    void theSystemResolverAndConnectorReachALocalServer() throws Exception {
        try (Fake fake = new Fake(OK)) {
            new PinnedWebhookPoster(false, TIMEOUT).post("http://127.0.0.1:" + fake.port() + "/x", BODY);
            assertEquals(1, fake.requests.size());
        }
        assertEquals("post webhook: ConnectException",
                failure(new PinnedWebhookPoster(false, TIMEOUT), "http://127.0.0.1:1/SECRETPATH"));
    }

    // ---- TLS ----------------------------------------------------------------------------------------------------

    /** A self-signed certificate for hooks.test only. Test data: it protects nothing. */
    private static SSLContext testTls() throws Exception {
        char[] password = "test-only".toCharArray();
        KeyStore store = KeyStore.getInstance("PKCS12");
        try (InputStream in = PinnedWebhookPosterTest.class.getResourceAsStream("/hooks-test.p12")) {
            store.load(in, password);
        }
        KeyManagerFactory keys = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm());
        keys.init(store, password);
        TrustManagerFactory trust = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm());
        trust.init(store);
        SSLContext context = SSLContext.getInstance("TLS");
        context.init(keys.getKeyManagers(), trust.getTrustManagers(), null);
        return context;
    }

    private static HttpsServer httpsServer(SSLContext context, List<String> seen) throws Exception {
        HttpsServer server = HttpsServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.setHttpsConfigurator(new HttpsConfigurator(context));
        server.createContext("/", x -> {
            var session = (ExtendedSSLSession) ((com.sun.net.httpserver.HttpsExchange) x).getSSLSession();
            String names = session.getRequestedServerNames().stream()
                    .map(n -> ((SNIHostName) n).getAsciiName()).reduce("", String::concat);
            seen.add(names + " " + new String(x.getRequestBody().readAllBytes(), StandardCharsets.UTF_8));
            x.sendResponseHeaders(200, -1);
            x.close();
        });
        server.start();
        return server;
    }

    @Test
    void tlsChecksTheCertificateAgainstTheHostNameNotTheAddress() throws Exception {
        SSLContext context = testTls();
        List<String> seen = new CopyOnWriteArrayList<>();
        HttpsServer server = httpsServer(context, seen);
        try {
            PinnedWebhookPoster poster = new PinnedWebhookPoster(true, TIMEOUT, always("203.0.113.10"),
                    to(server.getAddress().getPort()), context.getSocketFactory());
            poster.post("https://hooks.test/x", BODY);
            assertEquals(List.of("hooks.test " + BODY), seen);
            assertEquals(443, dialled.get(0).getPort());

            assertAll(
                    () -> assertEquals("post webhook: SSLHandshakeException",
                            failure(poster, "https://other.test/SECRETPATH"), "a certificate for another name"),
                    () -> assertEquals("post webhook: SSLHandshakeException",
                            failure(poster, "https://203.0.113.10/SECRETPATH"), "no name for the address"),
                    () -> assertEquals("post webhook: SSLHandshakeException",
                            failure(new PinnedWebhookPoster(true, TIMEOUT, always("203.0.113.10"),
                                    to(server.getAddress().getPort()), defaultTls()),
                                    "https://hooks.test/SECRETPATH"), "a certificate nobody trusts"));
            assertEquals(1, seen.size(), "nothing is sent to a server that fails the check");
        } finally {
            server.stop(0);
        }
    }

    /** Reads one request per connection, then writes a fixed reply and hangs up. */
    private static final class Fake implements AutoCloseable {
        final List<String> requests = new CopyOnWriteArrayList<>();
        private final ServerSocket server = new ServerSocket(0, 10, ip("127.0.0.1"));
        private final List<Throwable> errors = new ArrayList<>();

        Fake(String reply) throws IOException {
            Thread thread = new Thread(() -> {
                while (!server.isClosed()) {
                    try (Socket s = server.accept()) {
                        requests.add(read(s.getInputStream()));
                        OutputStream out = s.getOutputStream();
                        out.write(reply.getBytes(StandardCharsets.US_ASCII));
                        out.flush();
                        s.shutdownOutput();
                        s.getInputStream().readAllBytes();
                    } catch (IOException e) {
                        errors.add(e);
                    }
                }
            });
            thread.setDaemon(true);
            thread.start();
        }

        private static String read(InputStream in) throws IOException {
            ByteArrayOutputStream bytes = new ByteArrayOutputStream();
            int expected = -1;
            while (expected < 0 || bytes.size() < expected) {
                int b = in.read();
                if (b < 0) {
                    break;
                }
                bytes.write(b);
                String soFar = bytes.toString(StandardCharsets.ISO_8859_1);
                if (expected < 0 && soFar.endsWith("\r\n\r\n")) {
                    var length = java.util.regex.Pattern.compile("Content-Length: (\\d+)").matcher(soFar);
                    expected = bytes.size() + (length.find() ? Integer.parseInt(length.group(1)) : 0);
                }
            }
            return bytes.toString(StandardCharsets.UTF_8);
        }

        int port() {
            return server.getLocalPort();
        }

        @Override
        public void close() throws IOException {
            server.close();
        }
    }
}
