package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.FakeSmtp;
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
    private static NotificationProvider smtp(int port) {
        return Providers.email(new Providers.Smtp("127.0.0.1", port, "", "", "noreply@example.test", false));
    }

    @Test
    void accountMailReachesTheServerAsOnePlainMessageWithNoAgentFooter() throws Exception {
        try (FakeSmtp fake = new FakeSmtp()) {
            CompletableFuture<String> seen = fake.transcript();
            Mailer mailer = Providers.accountMailer(smtp(fake.port()));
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
        try (FakeSmtp fake = new FakeSmtp()) {
            CompletableFuture<String> seen = fake.transcript();
            smtp(fake.port()).send(new Notification("Deploy failed", "The build broke.", "builder", "ops", "ci",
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
                    () -> Providers.accountMailer(smtp(server.getLocalPort())).send("ann@example.test", "s", "t"));
            assertFalse(e.getMessage().contains("ann@example.test"), e.getMessage());
            assertEquals(null, e.getCause());
        }
    }

    private static void reply(OutputStream out, String line) throws IOException {
        out.write((line + "\r\n").getBytes(StandardCharsets.UTF_8));
        out.flush();
    }
}
