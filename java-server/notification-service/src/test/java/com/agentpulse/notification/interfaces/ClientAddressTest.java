package com.agentpulse.notification.interfaces;

import com.agentpulse.notification.infrastructure.Config;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import org.junit.jupiter.api.Test;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;

/** Runs the fixture that the Go service also runs ({@code client_address_test.go}). */
class ClientAddressTest {
    private static final Path FIXTURE = Path.of("../../docs/contract/fixtures/client-address.json");

    private static JsonNode fixture(String section) throws IOException {
        JsonNode cases = new ObjectMapper().readTree(Files.readString(FIXTURE)).get(section);
        assertFalse(cases.isEmpty(), "empty fixture");
        return cases;
    }

    @Test
    void everyFixtureCaseGivesTheExpectedAddress() throws IOException {
        for (JsonNode c : fixture("cases")) {
            Config config = Config.load(Map.of("TRUSTED_PROXY", c.get("trusted").asText()));
            List<String> lines = new ArrayList<>();
            c.get("forwardedFor").forEach(line -> lines.add(line.asText()));
            assertEquals(c.get("expected").asText(),
                    ClientAddress.resolve(c.get("peer").asText(), lines, config.trustedProxies()).address(),
                    c.get("name").asText());
        }
    }

    @Test
    void aBadTrustedProxyStopsStartUpAndNamesItsPosition() throws IOException {
        assertRefused("invalidSettings", "is not an IP address or a CIDR range");
    }

    @Test
    void aRangeThatTrustsEveryAddressStopsStartUp() throws IOException {
        assertRefused("trustAllSettings", "trusts every address; give the range of your proxy");
    }

    private static void assertRefused(String section, String message) throws IOException {
        for (JsonNode c : fixture(section)) {
            String value = c.get("value").asText();
            Config.InvalidConfigException e = assertThrows(Config.InvalidConfigException.class,
                    () -> Config.load(Map.of("TRUSTED_PROXY", value)), value);
            assertEquals("invalid TRUSTED_PROXY: entry " + c.get("entry").asInt() + " " + message, e.getMessage(), value);
        }
    }
}
