package com.agentpulse.notification.infrastructure;

import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

import javax.net.ssl.KeyManagerFactory;
import javax.net.ssl.SSLContext;
import javax.net.ssl.TrustManagerFactory;
import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.KeyStore;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

/**
 * The TLS checks of a {@code rediss://} address, against a small local TLS server that answers every command. It needs
 * no Redis. The certificate is made with the {@code keytool} of the running JDK and is trusted by the client.
 */
class JedisKeyStoreTlsTest {
    private static final char[] PASSWORD = "test-only".toCharArray();

    @Test
    void aCertificateThatNamesTheHostIsAccepted(@TempDir Path dir) throws Exception {
        SSLContext tls = tlsContext(dir, "dns:localhost");
        try (ServerSocket server = serve(tls);
             JedisKeyStore store = JedisKeyStore.connect(url(server), tls.getSocketFactory())) {
            assertEquals("PONG", store.get("any").orElseThrow(), "the server answered over TLS");
        }
    }

    @Test
    void aTrustedCertificateForADifferentHostIsRefused(@TempDir Path dir) throws Exception {
        SSLContext tls = tlsContext(dir, "dns:redis.example.invalid");
        try (ServerSocket server = serve(tls)) {
            assertThrows(RuntimeException.class, () -> JedisKeyStore.connect(url(server), tls.getSocketFactory()));
        }
    }

    private static String url(ServerSocket server) {
        return "rediss://default:secret@localhost:" + server.getLocalPort() + "/0";
    }

    private static SSLContext tlsContext(Path dir, String san) throws Exception {
        Path file = dir.resolve("server.p12");
        Process keytool = new ProcessBuilder(Path.of(System.getProperty("java.home"), "bin", "keytool").toString(),
                "-genkeypair", "-alias", "server", "-keyalg", "RSA", "-keysize", "2048", "-validity", "2",
                "-dname", "CN=test", "-ext", "san=" + san, "-storetype", "PKCS12", "-keystore", file.toString(),
                "-storepass", new String(PASSWORD)).redirectErrorStream(true).start();
        String output = new String(keytool.getInputStream().readAllBytes(), StandardCharsets.UTF_8);
        assertEquals(0, keytool.waitFor(), output);
        KeyStore keys = KeyStore.getInstance("PKCS12");
        try (InputStream in = Files.newInputStream(file)) {
            keys.load(in, PASSWORD);
        }
        KeyManagerFactory keyManagers = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm());
        keyManagers.init(keys, PASSWORD);
        TrustManagerFactory trust = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm());
        trust.init(keys);
        SSLContext context = SSLContext.getInstance("TLS");
        context.init(keyManagers.getKeyManagers(), trust.getTrustManagers(), null);
        return context;
    }

    /** Answers {@code +PONG} to every command of each connection until the server socket is closed. */
    private static ServerSocket serve(SSLContext tls) throws IOException {
        ServerSocket server = tls.getServerSocketFactory().createServerSocket(0, 8, InetAddress.getByName("localhost"));
        Thread acceptor = new Thread(() -> {
            while (!server.isClosed()) {
                try (Socket socket = server.accept()) {
                    BufferedReader in = new BufferedReader(new InputStreamReader(socket.getInputStream(), StandardCharsets.UTF_8));
                    OutputStream out = socket.getOutputStream();
                    for (String line = in.readLine(); line != null; line = in.readLine()) {
                        // A command is "*n", then n pairs of a length line and a value line.
                        for (int i = 2 * Integer.parseInt(line.substring(1)); i > 0; i--) {
                            in.readLine();
                        }
                        out.write("+PONG\r\n".getBytes(StandardCharsets.UTF_8));
                        out.flush();
                    }
                } catch (IOException e) {
                    // A refused handshake or the closed server socket ends this connection.
                }
            }
        }, "tls-redis-stub");
        acceptor.setDaemon(true);
        acceptor.start();
        return server;
    }
}
