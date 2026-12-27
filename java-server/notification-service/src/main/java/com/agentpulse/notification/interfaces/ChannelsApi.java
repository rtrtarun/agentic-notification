package com.agentpulse.notification.interfaces;

import com.agentpulse.notification.application.Channels;
import com.agentpulse.notification.application.Delivery;
import com.sun.net.httpserver.HttpExchange;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.io.IOException;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * {@code GET /api/channels} lists every channel with a masked target; {@code POST /api/channels/{id}/test} (admin)
 * sends one labelled test message through that channel only.
 */
final class ChannelsApi {
    static final String PREFIX = "/api/channels";
    private static final Logger LOG = LoggerFactory.getLogger(ChannelsApi.class);

    private final ApiSupport api;
    private final Channels.Settings settings;
    private final Channels.Tester tester;

    ChannelsApi(ApiSupport api, Channels.Settings settings, Channels.Tester tester) {
        this.api = api;
        this.settings = settings;
        this.tester = tester;
    }

    void handle(HttpExchange x) throws IOException {
        ApiSupport.Principal who = api.authenticate(x);
        if (who == null) {
            return;
        }
        String rest = x.getRequestURI().getPath().substring(PREFIX.length()).replaceAll("^/+|/+$", "");
        if (rest.isEmpty()) {
            if (!"GET".equals(x.getRequestMethod())) {
                api.methodNotAllowed(x, "GET");
                return;
            }
            list(x);
            return;
        }
        int slash = rest.indexOf('/');
        if (slash < 0 || !rest.substring(slash + 1).equals("test")) {
            api.error(x, 404, "not found");
        } else if (!"POST".equals(x.getRequestMethod())) {
            api.methodNotAllowed(x, "POST");
        } else if (!who.admin()) {
            api.error(x, 403, "admin access required");
        } else if (tester == null) {
            api.error(x, 503, "channel tests are not available");
        } else {
            test(x, rest.substring(0, slash));
        }
    }

    private void list(HttpExchange x) throws IOException {
        List<Map<String, Object>> out = new ArrayList<>();
        for (Channels.Channel c : Channels.describe(settings)) {
            Map<String, Object> m = new LinkedHashMap<>();
            m.put("id", c.id());
            m.put("name", c.name());
            m.put("configured", c.configured());
            if (!c.target().isEmpty()) {
                m.put("target", c.target());
            }
            m.put("receives", c.receives());
            m.put("setup", c.setup());
            if (!c.mode().isEmpty()) {
                m.put("mode", c.mode());
            }
            out.add(m);
        }
        api.reply(x, 200, Map.of("channels", out));
    }

    private void test(HttpExchange x, String id) throws IOException {
        try {
            tester.test(id);
        } catch (Channels.UnknownChannelException e) {
            api.error(x, 404, e.getMessage());
            return;
        } catch (Channels.NotConfiguredException e) {
            api.error(x, 409, e.getMessage());
            return;
        } catch (Channels.TooSoonException e) {
            x.getResponseHeaders().set("Retry-After", String.valueOf(Channels.TEST_GAP.toSeconds()));
            api.error(x, 429, e.getMessage());
            return;
        } catch (RuntimeException e) {
            // The send error can name hosts; log it, tell the caller only that it failed.
            LOG.error("channel test failed channel={} error={}", id, Delivery.redact(e.getMessage()));
            api.error(x, 502, "the test message could not be delivered; check the service logs");
            return;
        }
        api.reply(x, 200, Map.of("ok", true));
    }
}
