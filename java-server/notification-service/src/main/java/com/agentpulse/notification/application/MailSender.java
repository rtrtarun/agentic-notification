package com.agentpulse.notification.application;

import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.util.concurrent.ArrayBlockingQueue;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.ThreadPoolExecutor;
import java.util.concurrent.TimeUnit;

/**
 * Sends account mail after the HTTP answer. It uses one thread and a queue with a limit, as the Go service does.
 * A full queue drops the mail. The logs hold no address, no link and no error text from the provider, because
 * that text can contain an address.
 */
public final class MailSender implements AutoCloseable {
    private static final Logger LOG = LoggerFactory.getLogger(MailSender.class);
    /** The maximum number of mails that wait. */
    static final int QUEUE_SIZE = 100;

    private final Ports.Mailer mailer;
    private final ThreadPoolExecutor executor;

    public MailSender(Ports.Mailer mailer) {
        this(mailer, QUEUE_SIZE);
    }

    MailSender(Ports.Mailer mailer, int queueSize) {
        this.mailer = mailer;
        this.executor = new ThreadPoolExecutor(1, 1, 0, TimeUnit.MILLISECONDS, new ArrayBlockingQueue<>(queueSize), runnable -> {
            Thread thread = new Thread(runnable, "account-mail");
            thread.setDaemon(true);
            return thread;
        });
    }

    /** A job of the sender. It reads the account and then calls {@link #send}. */
    @FunctionalInterface
    public interface Job {
        void run() throws Exception;
    }

    /** Puts a job in the queue. A full queue or a closed sender drops it. */
    void enqueue(String purpose, Job job) {
        try {
            executor.execute(() -> {
                try {
                    job.run();
                } catch (Exception e) {
                    // The message of the error is not logged: it can hold an address.
                    LOG.error("account mail failed purpose={} error={}", purpose, e.getClass().getSimpleName());
                }
            });
        } catch (RejectedExecutionException e) {
            if (!executor.isShutdown()) {
                LOG.warn("account mail dropped: the queue is full purpose={}", purpose);
            }
        }
    }

    void send(String to, String subject, String text) {
        mailer.send(to, subject, text);
    }

    /**
     * Stops new mail and waits for the mail in the queue until the timeout. It returns the number of mails that
     * it did not send.
     */
    public int drain(java.time.Duration timeout) {
        executor.shutdown();
        try {
            if (!executor.awaitTermination(timeout.toMillis(), TimeUnit.MILLISECONDS)) {
                int left = executor.getQueue().size();
                executor.shutdownNow();
                return left;
            }
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return executor.shutdownNow().size();
        }
        return 0;
    }

    @Override
    public void close() {
        drain(java.time.Duration.ofSeconds(5));
    }
}
