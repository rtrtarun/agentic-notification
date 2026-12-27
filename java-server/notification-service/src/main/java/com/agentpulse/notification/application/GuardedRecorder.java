package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Ports.Recorder;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.util.concurrent.atomic.AtomicBoolean;
import java.util.function.Consumer;

/**
 * Keeps a counting failure away from what is being counted: a recorder that throws never skips a save or a queue
 * update and never changes an outcome. The first failure is logged, with the exception's type only; later ones are
 * silent.
 */
final class GuardedRecorder implements Recorder {
    private static final Logger LOG = LoggerFactory.getLogger(GuardedRecorder.class);

    private final Recorder recorder;
    private final AtomicBoolean logged = new AtomicBoolean();

    private GuardedRecorder(Recorder recorder) {
        this.recorder = recorder;
    }

    /** Guards {@code recorder}; null records nothing. */
    static Recorder of(Recorder recorder) {
        return recorder == null ? Recorder.NONE : new GuardedRecorder(recorder);
    }

    private void record(Consumer<Recorder> count) {
        try {
            count.accept(recorder);
        } catch (RuntimeException e) {
            if (logged.compareAndSet(false, true)) {
                LOG.warn("metrics recording failed; continuing without this count error={}", e.getClass().getSimpleName());
            }
        }
    }

    @Override
    public void notificationAccepted() {
        record(Recorder::notificationAccepted);
    }

    @Override
    public void decided(String attentionClass, String status) {
        record(r -> r.decided(attentionClass, status));
    }

    @Override
    public void budgetChecked(String result) {
        record(r -> r.budgetChecked(result));
    }

    @Override
    public void inlineDelivered(boolean ok) {
        record(r -> r.inlineDelivered(ok));
    }

    @Override
    public void digestStored(int events) {
        record(r -> r.digestStored(events));
    }

    @Override
    public void deliveryAttempted(String channel, String result) {
        record(r -> r.deliveryAttempted(channel, result));
    }

    @Override
    public void deliveryCapped(String channel) {
        record(r -> r.deliveryCapped(channel));
    }
}
