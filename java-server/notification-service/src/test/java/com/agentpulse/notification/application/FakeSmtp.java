package com.agentpulse.notification.application;

import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.CompletableFuture;

/** A local SMTP server that accepts one message and keeps what the client sent: the commands and the message. */
public final class FakeSmtp implements AutoCloseable {
    private final ServerSocket server;
    private final CompletableFuture<String> transcript;

    public FakeSmtp() throws IOException {
        this.server = new ServerSocket(0, 1, InetAddress.getByName("127.0.0.1"));
        this.transcript = CompletableFuture.supplyAsync(this::serveOne);
    }

    public int port() {
        return server.getLocalPort();
    }

    /** Completes when the client has ended its one session. */
    public CompletableFuture<String> transcript() {
        return transcript;
    }

    private String serveOne() {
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
    }

    private static void reply(OutputStream out, String line) throws IOException {
        out.write((line + "\r\n").getBytes(StandardCharsets.UTF_8));
        out.flush();
    }

    @Override
    public void close() throws IOException {
        server.close();
    }
}
