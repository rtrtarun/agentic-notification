package com.agentpulse.notification.infrastructure;

import org.junit.jupiter.api.Test;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

class MetricsTest {
    private static final Path FIXTURE = Path.of("../../docs/contract/providers/metrics-render.txt");

    /** The same calls as Go's {@code fixedRegistry}. */
    private static Metrics fixed() {
        Metrics m = new Metrics()
                .withSpanStats(() -> new long[] {7, 2, 1})
                .withRulesRefused(() -> true)
                .withQueueDepth(() -> Map.of("pending", 3, "dead", 1, "sent", 9));
        m.notificationAccepted();
        m.callbackDead();
        m.observeRequest("/notify", 202, 50_000);
        m.observeRequest("/webhooks/github", 202, 3_000_000);
        m.observeRequest("/webhooks/github", 200, 200_000_000);
        m.decided("critical", "sent");
        m.decided("standard", "queued");
        m.decided("standard", "queued");
        m.budgetChecked("allowed");
        m.digestStored(4);
        m.inlineDelivered(true);
        m.inlineDelivered(false);
        m.deliveryAttempted("email", "retry");
        m.deliveryAttempted("callback", "dead");
        m.deliveryCapped("sms");
        return m;
    }

    private static void assertLine(String text, String line) {
        assertTrue(("\n" + text).contains("\n" + line + "\n"), "no line " + line + " in:\n" + text);
    }

    @Test
    void rendersTheSameBytesAsGo() throws IOException {
        Metrics.Scrape scrape = fixed().scrape();
        assertEquals(Files.readString(FIXTURE).replace("\r\n", "\n"), scrape.text());
        assertEquals("", scrape.gaugeError());
    }

    @Test
    void valuesOutsideTheClosedSetsNeverBecomeLabels() {
        Metrics m = fixed();
        m.decided("standard", "something-new");
        m.decided("tenant-acme", "sent");
        m.budgetChecked("user@example.com");
        m.deliveryAttempted("pager", "sent");
        m.deliveryAttempted("email", "exploded");
        m.deliveryCapped(null);
        String text = m.scrape().text();
        assertLine(text, "attention_decisions_total{class=\"standard\",status=\"none\"} 1");
        assertLine(text, "delivery_jobs_total{channel=\"other\",result=\"sent\"} 1");
        assertLine(text, "delivery_capped_total{channel=\"other\"} 1");
        for (String never : new String[] {"tenant-", "example.com", "pager", "something-new", "exploded"}) {
            assertFalse(text.contains(never), never);
        }
    }

    @Test
    void bucketsAreCumulativeAndTheSlowestRequestsOnlyCountInInfinity() {
        Metrics m = new Metrics();
        m.observeRequest("/events", 500, Duration.ofSeconds(60).toNanos());
        m.observeRequest("/events", 503, Duration.ofSeconds(5).toNanos());
        String text = m.scrape().text();
        assertLine(text, "http_request_duration_seconds_bucket{route=\"/events\",code=\"5xx\",le=\"2.5\"} 0");
        assertLine(text, "http_request_duration_seconds_bucket{route=\"/events\",code=\"5xx\",le=\"5\"} 1");
        assertLine(text, "http_request_duration_seconds_bucket{route=\"/events\",code=\"5xx\",le=\"30\"} 1");
        assertLine(text, "http_request_duration_seconds_bucket{route=\"/events\",code=\"5xx\",le=\"+Inf\"} 2");
        assertLine(text, "http_request_duration_seconds_sum{route=\"/events\",code=\"5xx\"} 65");
        assertLine(text, "http_requests_total{route=\"/events\",code=\"5xx\"} 2");
    }

    @Test
    void withoutAnExporterOrAQueueSpansAreZeroAndTheGaugeIsAbsent() {
        String text = new Metrics().scrape().text();
        for (String result : new String[] {"dropped", "failed", "sent"}) {
            assertLine(text, "span_export_spans_total{result=\"" + result + "\"} 0");
        }
        assertFalse(text.contains("delivery_queue_jobs"));
    }

    @Test
    void aFailingQueueReadLeavesOutOnlyTheGauge() {
        Metrics.Scrape scrape = new Metrics().withQueueDepth(() -> {
            throw new IllegalStateException("db down");
        }).scrape();
        assertEquals("read delivery queue depth: db down", scrape.gaugeError());
        assertFalse(scrape.text().contains("delivery_queue_jobs"));
        assertLine(scrape.text(), "span_export_spans_total{result=\"sent\"} 0");
    }

    @Test
    void aSlowQueueReadTimesOutAndScrapesNeverStackReads() throws Exception {
        CountDownLatch release = new CountDownLatch(1);
        AtomicInteger reads = new AtomicInteger();
        Metrics m = new Metrics(Duration.ofMillis(50)).withQueueDepth(() -> {
            reads.incrementAndGet();
            try {
                release.await(10, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            return Map.of("pending", 1);
        });
        assertEquals("read delivery queue depth: timed out", m.scrape().gaugeError());
        Metrics.Scrape second = m.scrape();
        assertEquals("", second.gaugeError(), "a read is already running, so this scrape does not start one");
        assertFalse(second.text().contains("delivery_queue_jobs"));
        assertEquals(1, reads.get());

        release.countDown();
        long deadline = System.nanoTime() + Duration.ofSeconds(5).toNanos();
        while (!m.scrape().text().contains("delivery_queue_jobs{status=\"pending\"} 1")) {
            assertTrue(System.nanoTime() < deadline, "the gauge must come back once the read ends");
            Thread.sleep(10);
        }
    }

    @Test
    void theRefusedRulesGaugeIsZeroWithoutASupplier() {
        String text = new Metrics().scrape().text();
        assertTrue(text.contains("# TYPE rules_stored_list_refused gauge\nrules_stored_list_refused 0\n"), text);
        assertLine(new Metrics().withRulesRefused(() -> true).scrape().text(), "rules_stored_list_refused 1");
    }
}
