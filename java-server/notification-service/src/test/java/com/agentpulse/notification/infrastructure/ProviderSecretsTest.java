package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.Ports.PortException;
import com.agentpulse.notification.application.Targets;
import org.junit.jupiter.api.Test;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Send errors are logged and stored, so they never carry a webhook path, a header value or an address. */
class ProviderSecretsTest {
    private static PortException failure(NotificationProvider provider, Targets targets) {
        PortException e = assertThrows(PortException.class,
                () -> provider.send(new Notification("t", "m", "a", "o", "g", targets)));
        assertNull(e.getCause(), "a cause can quote what the message leaves out");
        return e;
    }

    @Test
    void webhookErrorsNeverNameTheUrl() {
        NotificationProvider webhook = Providers.webhook(false);
        for (String url : List.of("http://127.0.0.1:1/hooks/it's/SECRETPATH", "http://user:SECRETPATH@127.0.0.1:1/x",
                "http://127.0.0.1:1/a b/SECRETPATH", "ftp://host/SECRETPATH", "/SECRETPATH")) {
            String message = failure(webhook, new Targets(null, List.of(url), null)).getMessage();
            assertFalse(message.contains("SECRETPATH"), message);
        }
    }

    @Test
    void mailErrorsNeverNameAnAddress() {
        NotificationProvider mail = Providers.email(new Providers.Smtp("127.0.0.1", 1, "", "", "from@corp.io", false));
        // An address with no domain is refused before connecting, and the library quotes it.
        String message = failure(mail, new Targets(List.of("zebediah"), null, null)).getMessage();
        assertFalse(message.contains("zebediah"), message);
        assertEquals("550 <a***@example.com> and b***@other.org, from f***@corp.io",
                Providers.maskAddresses("550 <alice@example.com> and bob@other.org, from from@corp.io", "from@corp.io",
                        List.of("alice@example.com")));
    }

    @Test
    void aShorterAddressNeverHalfMasksALongerOne() {
        assertEquals("550 j***@x.com and b***@x.com", Providers.maskAddresses("550 jimbob@x.com and bob@x.com",
                "from@corp.io", List.of("bob@x.com", "jimbob@x.com")));
    }

    @Test
    void aRefusedSmsHeaderIsNotQuoted() {
        SmsGateways.Http gateway = new SmsGateways.Http("http://127.0.0.1:1/x",
                Map.of("Authorization", "Bearer SECRETKEY\nmore"), "");
        PortException e = assertThrows(PortException.class, () -> gateway.send("+14155550100", "hi"));
        assertTrue(e.getMessage().startsWith("send sms:") && !e.getMessage().contains("SECRETKEY"), e.getMessage());
        assertNull(e.getCause());
    }
}
