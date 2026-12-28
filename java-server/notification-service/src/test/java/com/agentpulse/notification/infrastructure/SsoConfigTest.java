package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.Main;
import org.junit.jupiter.api.Test;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** The single sign-on settings, with Go's names and refusals. */
class SsoConfigTest {
    private static Config.Sso sso(Map<String, String> env) {
        return Config.load(env).sso();
    }

    @Test
    void singleSignOnIsOffByDefault() {
        assertFalse(sso(Map.of()).enabled());
        assertNull(Main.singleSignOn(sso(Map.of())));
    }

    @Test
    void valuesAreReadAsInGo() {
        Config.Sso s = sso(Map.of("PUBLIC_URL", " https://api.example// ", "OIDC_ISSUER", " https://idp ",
                "OIDC_CLIENT_ID", "id", "OIDC_CLIENT_SECRET", "top secret ", "AUTH_SECRET", " signing ",
                "OIDC_ALLOWED_DOMAINS", "a.com, ,b.com"));
        assertEquals("https://api.example", s.publicUrl());
        assertEquals("https://idp", s.issuer());
        assertEquals(List.of("a.com", "b.com"), s.allowedDomains());
        assertEquals("top secret ", s.clientSecret());
        assertEquals(" signing ", s.authSecret());
        assertFalse(s.toString().contains("secret"));
        assertEquals("Single sign-on", Main.singleSignOn(s).name());
    }

    @Test
    void anEntraTenantIsAShortcut() {
        Config.Sso s = sso(Map.of("ENTRA_TENANT_ID", "contoso", "OIDC_CLIENT_ID", "id", "OIDC_CLIENT_SECRET", "s",
                "PUBLIC_URL", "https://api.example"));
        assertEquals("https://login.microsoftonline.com/contoso/v2.0", Main.oidcSettings(s, "cb").issuer());
        assertEquals("Microsoft", Main.singleSignOn(s).name());
    }

    @Test
    void aBadSettingStopsTheStart() {
        Exception noPublicUrl = assertThrows(Config.InvalidConfigException.class,
                () -> Main.singleSignOn(sso(Map.of("OIDC_ISSUER", "https://idp"))));
        assertTrue(noPublicUrl.getMessage().contains("PUBLIC_URL"));
        Exception plainHttp = assertThrows(Config.InvalidConfigException.class,
                () -> Main.singleSignOn(sso(Map.of("OIDC_ISSUER", "http://localhost:9", "OIDC_CLIENT_ID", "id",
                        "OIDC_CLIENT_SECRET", "s", "PUBLIC_URL", "https://api.example"))));
        assertEquals("single sign-on: oidc issuer must be an https address", plainHttp.getMessage());
    }
}
