package com.agentpulse.notification.infrastructure;

import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Secret settings from files, the placeholder and the start-up warnings (milestone 45g, finding L1). */
class SecretSettingTest {
    /** Stands for a secret value. It must never appear in an error or a warning. */
    private static final String SENTINEL = "sentinel-value-5d1c";

    @TempDir
    Path dir;

    private String file(String content) throws IOException {
        Path path = Files.createTempFile(dir, "secret", "");
        Files.writeString(path, content);
        return path.toString();
    }

    @Test
    void everySecretSettingAcceptsAFileWithoutOneNewline() throws IOException {
        for (String name : Config.SECRET_SETTINGS) {
            Map<String, String> out = Config.resolveSecrets(Map.of(name + "_FILE", file(SENTINEL + "\r\n")));
            assertEquals(SENTINEL, out.get(name), name);
            assertFalse(out.containsKey(name + "_FILE"), name);
            assertEquals(out, Config.resolveSecrets(out), "a second call changes nothing");
        }
        assertEquals("a\n", Config.resolveSecrets(Map.of("API_KEY_FILE", file("a\n\n"))).get("API_KEY"));
    }

    @Test
    void loadReadsSecretFiles() throws IOException {
        Config c = Config.load(Map.of("API_KEY_FILE", file("key-from-file\n"), "SMTP_PASSWORD_FILE", file("from-file\n")));
        assertEquals("key-from-file", c.apiKey());
        assertEquals("from-file", c.smtpPassword());
    }

    @Test
    void badSecretSettingsStopTheStartWithoutTheValue() throws IOException {
        String missing = dir.resolve(SENTINEL).toString();
        List<Map<String, String>> bad = List.of(
                Map.of("API_KEY", SENTINEL, "API_KEY_FILE", file(SENTINEL)),
                Map.of("API_KEY_FILE", missing),
                Map.of("API_KEY_FILE", SENTINEL),
                Map.of("API_KEY_FILE", dir.toString()),
                Map.of("API_KEY_FILE", file("")),
                Map.of("API_KEY_FILE", file(" \t\n")),
                Map.of("API_KEY_FILE", file("a".repeat((64 << 10) + 1))),
                Map.of("GITHUB_WEBHOOK_SECRET", "change-me"),
                Map.of("SMTP_PASSWORD_FILE", file("change-me\n")),
                Map.of("DATABASE_URL", "postgres://u:" + SENTINEL + "@ho st/db"),
                Map.of("REDIS_URL_FILE", file("redis://:" + SENTINEL + "@host\n\n x")));
        for (Map<String, String> env : bad) {
            var error = assertThrows(Config.InvalidConfigException.class, () -> Config.load(env), env.keySet().toString());
            String setting = env.keySet().iterator().next().replace("_FILE", "");
            assertTrue(error.getMessage().contains(setting), error.getMessage());
            assertFalse(error.getMessage().contains(SENTINEL), error.getMessage());
            assertFalse(error.getMessage().contains(dir.toString()), error.getMessage());
            assertEquals(null, error.getCause(), "a cause can hold the value or the path");
        }
    }

    @Test
    void localDefaultsAndAShortKeyWarnWithoutTheValue() {
        List<String> warnings = Config.load(Map.of("API_KEY", "local-dev-key",
                "GITHUB_WEBHOOK_SECRET", "local-dev-webhook-secret")).startupWarnings();
        assertEquals(3, warnings.size(), warnings.toString());
        for (String warning : warnings) {
            assertFalse(warning.contains("local-dev"), warning);
        }
        assertEquals(2, Config.load(Map.of("API_KEY", "contract-key")).startupWarnings().size());
        List<String> shortKey = Config.load(Map.of("API_KEY", SENTINEL)).startupWarnings();
        assertEquals(1, shortKey.size(), shortKey.toString());
        assertFalse(shortKey.get(0).contains(SENTINEL));

        List<String> smtp = Config.load(Map.of("SMTP_PASSWORD", "password")).startupWarnings();
        assertEquals(1, smtp.size(), smtp.toString());
        assertTrue(smtp.get(0).startsWith("SMTP_PASSWORD is a published"), smtp.get(0));
        assertTrue(Config.load(Map.of("SMTP_PASSWORD", SENTINEL)).startupWarnings().isEmpty());

        Map<String, String> good = new HashMap<>();
        good.put("API_KEY", "k".repeat(32));
        assertTrue(Config.load(good).startupWarnings().isEmpty());
    }
}
