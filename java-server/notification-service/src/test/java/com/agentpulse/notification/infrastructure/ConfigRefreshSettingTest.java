package com.agentpulse.notification.infrastructure;

import org.junit.jupiter.api.Test;

import java.time.Duration;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

/** CONFIG_REFRESH_INTERVAL has the Go service's name, default and limits. */
class ConfigRefreshSettingTest {
    private static Duration interval(String value) {
        return Config.load(Map.of("CONFIG_REFRESH_INTERVAL", value)).configRefreshInterval();
    }

    @Test
    void theDefaultIsTenSecondsAndZeroTurnsItOff() {
        assertEquals(Duration.ofSeconds(10), Config.load(Map.of()).configRefreshInterval());
        assertEquals(Duration.ZERO, interval("0"));
        assertEquals(Duration.ZERO, interval("0s"));
        assertEquals(Duration.ofSeconds(1), interval("1s"));
    }

    @Test
    void anUnusableValueStopsTheStart() {
        for (String bad : List.of("500ms", "-1s", "soon", "10")) {
            assertThrows(Config.InvalidConfigException.class, () -> interval(bad), bad);
        }
    }
}
