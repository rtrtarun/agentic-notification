package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Targets;
import org.junit.jupiter.api.Test;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** The text message settings: Go's names, defaults and refusals. */
class SmsConfigTest {
    @Test
    void textMessagesAreOffByDefaultWithAFiftyADayCap() {
        Config.Sms sms = Config.load(Map.of()).sms();
        assertEquals("", sms.gateway());
        assertFalse(sms.enabled());
        assertEquals(50, sms.dailyLimit());
        assertTrue(Config.load(Map.of()).targets().sms().isEmpty());
    }

    @Test
    void aMockGatewayWithNumbersTurnsSmsOnAndSmsIsAcceptedAsARoute() {
        Config c = Config.load(Map.of("SMS_GATEWAY", " Mock ", "SMS_RECIPIENTS", "+14155550100, +14155550101",
                "NOTIFY_STANDARD_CHANNELS", "sms", "SMS_DAILY_LIMIT", "0"));
        assertTrue(c.sms().enabled());
        assertEquals(List.of("+14155550100", "+14155550101"), c.targets().sms());
        assertEquals(List.of("sms"), c.standardChannels());
        assertEquals(0, c.sms().dailyLimit());
        assertEquals(List.of("sms"), c.targets().channels());
    }

    @Test
    void numbersWithoutAGatewayStayOff() {
        Config c = Config.load(Map.of("SMS_RECIPIENTS", "+14155550100"));
        assertFalse(c.sms().enabled());
        assertTrue(c.targets().sms().isEmpty());
    }

    @Test
    void theHttpGatewayNeedsAnAddressAndReadsHeadersAndABody() {
        Config c = Config.load(Map.of("SMS_GATEWAY", "http", "SMS_HTTP_URL", "https://sms.example/send",
                "SMS_HTTP_HEADERS", "Authorization=Bearer abc, X-Key=1", "SMS_HTTP_BODY", "{\"n\":\"{{to}}\"}"));
        assertEquals(Map.of("Authorization", "Bearer abc", "X-Key", "1"), c.sms().httpHeaders());
        assertEquals("{\"n\":\"{{to}}\"}", c.sms().httpBody());
    }

    @Test
    void mistakesStopTheStart() {
        assertThrows(Config.InvalidConfigException.class, () -> Config.load(Map.of("SMS_GATEWAY", "pigeon")));
        assertThrows(Config.InvalidConfigException.class, () -> Config.load(Map.of("SMS_GATEWAY", "sns")));
        assertThrows(Config.InvalidConfigException.class, () -> Config.load(Map.of("SMS_GATEWAY", "http")));
        assertThrows(Config.InvalidConfigException.class,
                () -> Config.load(Map.of("SMS_GATEWAY", "http", "SMS_HTTP_URL", "ftp://x/y")));
        assertThrows(Config.InvalidConfigException.class, () -> Config.load(Map.of("SMS_RECIPIENTS", "12345")));
        assertThrows(Config.InvalidConfigException.class, () -> Config.load(Map.of("SMS_HTTP_HEADERS", "no-equals")));
        assertThrows(Config.InvalidConfigException.class, () -> Config.load(Map.of("SMS_DAILY_LIMIT", "100001")));
        var e = assertThrows(Config.InvalidConfigException.class, () -> Config.load(Map.of("NOTIFY_STANDARD_CHANNELS", "pager")));
        assertTrue(e.getMessage().contains("(use email, slack, teams or sms)"), e.getMessage());
    }

    @Test
    void theTargetsKeepTextNumbersSeparateFromOtherChannels() {
        Targets t = new Targets(List.of("a@x.com"), null, null, List.of("+14155550100"));
        assertEquals(List.of("email", "sms"), t.channels());
        assertTrue(t.only("email").sms().isEmpty());
        assertEquals(List.of("+14155550100"), t.only("sms").sms());
        assertTrue(t.only("sms").email().isEmpty());
    }
}
