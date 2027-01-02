package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Ports.Mailer;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.Ports.PortException;
import com.agentpulse.notification.application.Targets;
import org.junit.jupiter.api.Test;

import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * The success path of Java's SMTP provider against a local fake SMTP server (finding F9), and account mail through it:
 * one message to one address, with no agent footer.
 */
class AccountMailSmtpTest {
    /** Accepts one message and returns what the client sent: the envelope and the DATA part. */
    private static CompletableFuture<String> serveOne(ServerSocket server) {
        return CompletableFuture.supplyAsync(() -> {
            StringBuilder seen = new StringBuilder();
            try (Socket socket = server.accept();
                 BufferedReader in = new BufferedReader(new InputStreamReader(socket.getInputStream(), StandardCharsets.UTF_8));
                 OutputStream out = socket.getOutputStream()) {
                reply(out, "220 fake ready");
                boolean data = false;
                for (String line = in.readLine(); line != null; line = in.readLine()) {
                    if (data) {
                        if (line.equals(".")) {
                            data = false;
                            reply(out, "250 queued");
                        } else {
                            seen.append(line).append('\n');
                        }
                        continue;
                    }
                    seen.append(line).append('\n');
                    String word = line.toUpperCase();
                    if (word.startsWith("EHLO") || word.startsWith("HELO")) {
                        reply(out, "250 fake");
                    } else if (word.startsWith("DATA")) {
                        data = true;
                        reply(out, "354 go on");
                    } else if (word.startsWith("QUIT")) {
                        reply(out, "221 bye");
                        break;
                    } else {
                        reply(out, "250 ok");
                    }
                }
            } catch (IOException e) {
                seen.append("IO ").append(e.getMessage());
            }
            return seen.toString();
        });
    }

    private static void reply(OutputStream out, String line) throws IOException {
        out.write((line + "\r\n").getBytes(StandardCharsets.UTF_8));
        out.flush();
    }

    private static NotificationProvider smtp(ServerSocket server) {
        return Providers.email(new Providers.Smtp("127.0.0.1", server.getLocalPort(), "", "", "noreply@example.test", false));
    }

    @Test
    void accountMailReachesTheServerAsOnePlainMessageWithNoAgentFooter() throws Exception {
        try (ServerSocket server = new ServerSocket(0, 1, InetAddress.getByName("127.0.0.1"))) {
            CompletableFuture<String> seen = serveOne(server);
            Mailer mailer = Providers.accountMailer(smtp(server));
            mailer.send("ann@example.test", "Reset your password", "Open this link:\n\nhttps://console.test/#/reset-password?token=abc");
            String transcript = seen.get(10, TimeUnit.SECONDS);
            assertTrue(transcript.contains("MAIL FROM:<noreply@example.test>"), transcript);
            assertTrue(transcript.contains("RCPT TO:<ann@example.test>"), transcript);
            assertTrue(transcript.contains("Subject: Reset your password"), transcript);
            assertTrue(transcript.contains("reset-password?token=abc"), transcript);
            assertFalse(transcript.contains("Agent:") || transcript.contains("Owner:") || transcript.contains("Group:"), transcript);
        }
    }

    @Test
    void anEventMailKeepsItsAgentFooter() throws Exception {
        try (ServerSocket server = new ServerSocket(0, 1, InetAddress.getByName("127.0.0.1"))) {
            CompletableFuture<String> seen = serveOne(server);
            smtp(server).send(new Notification("Deploy failed", "The build broke.", "builder", "ops", "ci",
                    new Targets(List.of("ann@example.test"), null, null, null)));
            String transcript = seen.get(10, TimeUnit.SECONDS);
            assertTrue(transcript.contains("Agent: builder") && transcript.contains("Owner: ops") && transcript.contains("Group: ci"),
                    transcript);
        }
    }

    @Test
    void aRefusedMailFailsWithoutTheAddressInTheError() throws Exception {
        try (ServerSocket server = new ServerSocket(0, 1, InetAddress.getByName("127.0.0.1"))) {
            CompletableFuture.runAsync(() -> {
                try (Socket socket = server.accept(); OutputStream out = socket.getOutputStream()) {
                    reply(out, "554 no service for ann@example.test");
                } catch (IOException ignored) {
                    // the client went away
                }
            });
            PortException e = assertThrows(PortException.class,
                    () -> Providers.accountMailer(smtp(server)).send("ann@example.test", "s", "t"));
            assertFalse(e.getMessage().contains("ann@example.test"), e.getMessage());
            assertEquals(null, e.getCause());
        }
    }
}
