package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Status;
import com.agentpulse.notification.infrastructure.Config;
import com.agentpulse.notification.infrastructure.Providers;
import com.agentpulse.notification.infrastructure.SmsGateways;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;

import java.time.Clock;
import java.util.ArrayList;
import java.util.List;
import java.util.UUID;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

/**
 * The live checks of the delivery providers (milestone 49c), the same as Go's {@code live_test.go}. They send real
 * messages through real accounts. Only {@code mvn -Plive test} runs them, and each test is skipped unless its
 * {@code LIVE_*} variables are set. No assertion prints a provider error that can quote an address.
 */
@Tag("live")
class LiveDeliveryTest {

    @Test
    void smtpDeliversWithStartTlsRequired() {
        smtp(env("LIVE_SMTP_PASSWORD")).send(notification("Live check: SMTP (Java)", emailTargets()));
    }

    @Test
    void smtpDeliversACriticalEventInline() {
        sendCritical(smtp(env("LIVE_SMTP_PASSWORD")), emailTargets());
    }

    @Test
    void smtpRefusesAWrongPasswordWithoutQuotingIt() {
        String wrong = "wrong-password-for-the-live-check";
        NotificationProvider provider = smtp(wrong);
        Targets targets = emailTargets();
        RuntimeException e = assertThrows(RuntimeException.class,
                () -> provider.send(notification("Live check: must not arrive", targets)));
        assertNotQuoted(e, wrong, env("LIVE_EMAIL_TO"));
    }

    @Test
    void novuTriggersTheWorkflowForACriticalEvent() {
        sendCritical(novu(env("LIVE_NOVU_API_KEY"), workflow()), emailTargets());
    }

    @Test
    void novuRefusesAWrongKeyAsPermanent() {
        assertPermanent("wrong-key-for-the-live-check", workflow());
    }

    @Test
    void novuDoesNotCountAnUnknownWorkflowAsSent() {
        // Novu can answer 2xx and then not run the workflow. That failure is not permanent.
        NotificationProvider provider = novu(env("LIVE_NOVU_API_KEY"), "live-check-no-such-workflow");
        Targets targets = emailTargets();
        RuntimeException e = assertThrows(RuntimeException.class,
                () -> provider.send(notification("Live check: must not arrive", targets)));
        assertNotQuoted(e, env("LIVE_NOVU_API_KEY"), env("LIVE_EMAIL_TO"));
    }

    @Test
    void aFailedNovuTriggerFallsBackToSmtp() {
        env("LIVE_NOVU_API_KEY");
        NotificationProvider refused = novu("wrong-key-for-the-live-check", workflow());
        sendCritical(Providers.fallback(refused, smtp(env("LIVE_SMTP_PASSWORD"))), emailTargets());
    }

    @Test
    void snsTextsACriticalEventInline() {
        sendCritical(sms(), new Targets(null, null, null, List.of(env("LIVE_SMS_TO"))));
    }

    @Test
    void aCriticalEventGoesByEmailAndTextInline() {
        Targets targets = new Targets(List.of(env("LIVE_EMAIL_TO")), null, null, List.of(env("LIVE_SMS_TO")));
        try (Providers.FanOut all = Providers.all(List.of(smtp(env("LIVE_SMTP_PASSWORD")), sms()))) {
            sendCritical(all, targets);
        }
    }

    /** The pipeline sends a critical event on this thread, so the provider has answered before handle returns. */
    private static void sendCritical(NotificationProvider provider, Targets targets) {
        Pipeline pipeline = new Pipeline(Fakes.engine(), provider, new Fakes.RecordingRepository(new ArrayList<>()))
                .withCriticalTargets(targets);
        Event sent = pipeline.handle(Fakes.event("live-" + UUID.randomUUID(), "security_advisory"));
        assertEquals(Status.SENT, sent.getDecisionState().getStatus());
    }

    private static void assertPermanent(String key, String workflow) {
        NotificationProvider provider = novu(key, workflow);
        Targets targets = emailTargets();
        Delivery.PermanentException e = assertThrows(Delivery.PermanentException.class,
                () -> provider.send(notification("Live check: must not arrive", targets)),
                "the service does not count this trigger as a permanent failure; record a finding");
        assertNotQuoted(e, key, env("LIVE_EMAIL_TO"));
    }

    private static void assertNotQuoted(RuntimeException e, String secret, String address) {
        String message = String.valueOf(e.getMessage());
        assertFalse(message.contains(secret), "the error quotes a secret");
        assertFalse(message.contains(address), "the error quotes the address");
    }

    private static NotificationProvider smtp(String password) {
        int port = Integer.parseInt(optional("LIVE_SMTP_PORT", String.valueOf(Config.DEFAULT_SMTP_PORT)));
        return Providers.email(new Providers.Smtp(env("LIVE_SMTP_HOST"), port, env("LIVE_SMTP_USERNAME"), password,
                env("LIVE_SMTP_SENDER"), true));
    }

    private static NotificationProvider novu(String key, String workflow) {
        return Providers.novu(optional("LIVE_NOVU_API_URL", "https://api.novu.co"), key, workflow);
    }

    private static NotificationProvider sms() {
        Config.Aws aws = new Config.Aws(env("LIVE_AWS_REGION"), env("LIVE_AWS_ACCESS_KEY_ID"),
                env("LIVE_AWS_SECRET_ACCESS_KEY"), optional("LIVE_AWS_SESSION_TOKEN", ""));
        return Providers.sms(new SmsGateways.Sns(aws, Clock.systemUTC()));
    }

    private static String workflow() {
        return optional("LIVE_NOVU_WORKFLOW_ID", "attention-orchestration");
    }

    private static Targets emailTargets() {
        return new Targets(List.of(env("LIVE_EMAIL_TO")), null, null, null);
    }

    private static Notification notification(String title, Targets targets) {
        return new Notification(title, "A live check of the delivery providers. No action is necessary.",
                "live-check", "", "milestone-49c", targets);
    }

    /** The value of a variable that the test needs. The test is skipped without it. */
    private static String env(String name) {
        String value = System.getenv(name);
        assumeTrue(value != null && !value.isEmpty(), "set " + name + " to run this check");
        return value;
    }

    private static String optional(String name, String fallback) {
        String value = System.getenv(name);
        return value == null || value.isEmpty() ? fallback : value;
    }
}
