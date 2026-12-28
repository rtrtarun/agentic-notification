package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Ports.EventPurger;
import com.agentpulse.notification.application.Ports.EventRepository;
import com.agentpulse.notification.application.Ports.PortException;
import com.agentpulse.notification.application.Ports.ReservationState;
import com.agentpulse.notification.application.Ports.ReserveResult;
import com.agentpulse.notification.domain.DecisionState;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Status;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.ObjectMapper;

import javax.sql.DataSource;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Timestamp;
import java.sql.Types;
import java.time.Duration;
import java.time.Instant;
import java.time.temporal.ChronoUnit;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;

/** Stores events in the {@code events} table the Go service migrates. All SQL for events lives here. */
public final class PostgresEventRepository implements EventRepository, EventPurger {
    private static final ObjectMapper JSON = new ObjectMapper();
    private static final TypeReference<Map<String, Object>> MAP = new TypeReference<>() {};

    private static final String COLUMNS = "id, source, event_type, repository, attention_class, decision_status, "
            + "decision_reason, decision_model_version, decision_confidence, decision_matched_rule, payload, "
            + "dedup_key, thread_id, merged_into, created_at, trace_id, parent_event_id, agent_name";

    private static final String INSERT_COLUMNS = "id, source, event_type, repository, attention_class, "
            + "decision_status, decision_reason, decision_model_version, decision_confidence, decision_matched_rule, "
            + "payload, dedup_key, thread_id, merged_into, attention_state, trace_id, parent_event_id, agent_name";
    private static final String INSERT_VALUES = "?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?::jsonb, ?, ?, ?, 'done', ?, ?, ?";

    /**
     * Replaces an existing row only when it is a reservation whose lease has passed, as in Go. The database clock
     * decides, so every replica of both services agrees. The columns this service does not write (the tenant ones)
     * take the values a new row would have.
     */
    private static final String TAKE_OVER_STALE = " ON CONFLICT (id) DO UPDATE SET "
            + "source = EXCLUDED.source, event_type = EXCLUDED.event_type, repository = EXCLUDED.repository, "
            + "attention_class = EXCLUDED.attention_class, decision_status = EXCLUDED.decision_status, "
            + "decision_reason = EXCLUDED.decision_reason, decision_model_version = EXCLUDED.decision_model_version, "
            + "decision_confidence = EXCLUDED.decision_confidence, "
            + "decision_matched_rule = EXCLUDED.decision_matched_rule, payload = EXCLUDED.payload, "
            + "dedup_key = EXCLUDED.dedup_key, thread_id = EXCLUDED.thread_id, merged_into = EXCLUDED.merged_into, "
            + "attention_state = EXCLUDED.attention_state, trace_id = EXCLUDED.trace_id, "
            + "parent_event_id = EXCLUDED.parent_event_id, agent_name = EXCLUDED.agent_name, "
            + "tenant_id = EXCLUDED.tenant_id, recipient_id = EXCLUDED.recipient_id, "
            + "idempotency_key = EXCLUDED.idempotency_key, in_app = EXCLUDED.in_app, title = EXCLUDED.title, "
            + "body = EXCLUDED.body, created_at = EXCLUDED.created_at, reserved_until = EXCLUDED.reserved_until "
            + "WHERE events.decision_status = 'sending' "
            + "AND (events.reserved_until IS NULL OR events.reserved_until < NOW())";

    /**
     * Bounds the whole reservation, which runs before a critical send; the same limit as Go. It covers the wait for a
     * pooled connection, the write and the read of the answer, so a hung database cannot hold the alert back.
     */
    private static final int RESERVE_TIMEOUT_SECONDS = 5;
    /** Frees the connection of a reservation that was given up on; the caller does not wait for this. */
    private static final int RESERVE_NETWORK_TIMEOUT_MILLIS = 10_000;
    /** Runs reservations, so the caller can stop waiting: a socket write or connect has no other deadline. */
    private static final ExecutorService RESERVATIONS = Executors.newCachedThreadPool(r -> {
        Thread t = new Thread(r, "event-reserve");
        t.setDaemon(true);
        return t;
    });
    /** Bounds the writes that finish a reservation; the same limit as Go. */
    private static final int FINISH_TIMEOUT_SECONDS = 2;
    /** Bounds a hung purge. It is the purge interval, far more than a healthy purge needs. */
    private static final int PURGE_TIMEOUT_SECONDS = 3600;

    private final DataSource dataSource;

    public PostgresEventRepository(DataSource dataSource) {
        this.dataSource = dataSource;
    }

    @Override
    public void save(Event event) {
        String sql = "INSERT INTO events (" + INSERT_COLUMNS + ") VALUES (" + INSERT_VALUES + ")" + TAKE_OVER_STALE;
        String payload = payload(event);
        try (Connection c = dataSource.getConnection(); PreparedStatement ps = c.prepareStatement(sql)) {
            bind(ps, event, status(event), payload);
            ps.executeUpdate();
        } catch (SQLException e) {
            throw new PortException("save event", e);
        }
    }

    @Override
    public ReservationState lookup(String id) {
        try (Connection c = dataSource.getConnection()) {
            return lookup(c, id);
        } catch (SQLException e) {
            throw new PortException("look up event reservation", e);
        }
    }

    private static ReservationState lookup(Connection c, String id) throws SQLException {
        String sql = "SELECT COALESCE(decision_status, '') = 'sending', COALESCE(reserved_until < NOW(), TRUE) "
                + "FROM events WHERE id = ?";
        try (PreparedStatement ps = c.prepareStatement(sql)) {
            ps.setString(1, id);
            try (ResultSet rs = ps.executeQuery()) {
                if (!rs.next()) {
                    return ReservationState.ABSENT;
                }
                if (!rs.getBoolean(1)) {
                    return ReservationState.DONE;
                }
                return rs.getBoolean(2) ? ReservationState.STALE : ReservationState.IN_FLIGHT;
            }
        }
    }

    /**
     * One statement, so of any number of concurrent callers, in either service, at most one succeeds. It answers within
     * {@link #RESERVE_TIMEOUT_SECONDS} or throws, and the pipeline then sends without the duplicate guard. A write
     * that was given up on can still commit later; the pipeline's complete-then-save covers that.
     */
    @Override
    public ReserveResult reserve(Event event, Duration lease) {
        String payload = payload(event);
        Event copy = event.copy(); // the send changes the event while an abandoned write may still read it
        Future<ReserveResult> write = RESERVATIONS.submit(() -> write(copy, lease, payload));
        try {
            return write.get(RESERVE_TIMEOUT_SECONDS, TimeUnit.SECONDS);
        } catch (TimeoutException e) {
            write.cancel(true);
            throw new PortException("reserve event: no answer in " + RESERVE_TIMEOUT_SECONDS + " seconds", e);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new PortException("reserve event: interrupted", e);
        } catch (ExecutionException e) {
            throw new PortException("reserve event", e.getCause());
        }
    }

    private ReserveResult write(Event event, Duration lease, String payload) throws SQLException {
        String sql = "INSERT INTO events (" + INSERT_COLUMNS + ", reserved_until) VALUES (" + INSERT_VALUES
                + ", NOW() + ? * INTERVAL '1 microsecond')" + TAKE_OVER_STALE + " RETURNING id";
        try (Connection c = dataSource.getConnection()) {
            c.setNetworkTimeout(Runnable::run, RESERVE_NETWORK_TIMEOUT_MILLIS); // the pool restores it on return
            try (PreparedStatement ps = c.prepareStatement(sql)) {
                ps.setQueryTimeout(RESERVE_TIMEOUT_SECONDS);
                bind(ps, event, Status.SENDING, payload);
                ps.setLong(18, lease.dividedBy(ChronoUnit.MICROS.getDuration()));
                try (ResultSet rs = ps.executeQuery()) {
                    if (rs.next()) {
                        return ReserveResult.RESERVED;
                    }
                }
            }
            // Held, or changed between the two statements: either way the sender retries.
            return lookup(c, event.getId()) == ReservationState.DONE ? ReserveResult.DONE : ReserveResult.HELD;
        }
    }

    @Override
    public void complete(Event event) {
        String sql = "UPDATE events SET source = ?, event_type = ?, repository = ?, attention_class = ?, "
                + "decision_status = ?, decision_reason = ?, decision_model_version = ?, decision_confidence = ?, "
                + "decision_matched_rule = ?, payload = ?::jsonb, dedup_key = ?, thread_id = ?, merged_into = ?, "
                + "attention_state = 'done', trace_id = ?, parent_event_id = ?, agent_name = ?, reserved_until = NULL "
                + "WHERE id = ? AND tenant_id = 'default' AND decision_status = 'sending'";
        String payload = payload(event);
        try (Connection c = dataSource.getConnection(); PreparedStatement ps = c.prepareStatement(sql)) {
            ps.setQueryTimeout(FINISH_TIMEOUT_SECONDS);
            int next = bindValues(ps, 1, event, status(event), payload);
            ps.setString(next, event.getId());
            ps.executeUpdate();
        } catch (SQLException e) {
            throw new PortException("complete event reservation", e);
        }
    }

    @Override
    public void release(Event event) {
        String sql = "DELETE FROM events WHERE id = ? AND tenant_id = 'default' AND decision_status = 'sending'";
        try (Connection c = dataSource.getConnection(); PreparedStatement ps = c.prepareStatement(sql)) {
            ps.setQueryTimeout(FINISH_TIMEOUT_SECONDS);
            ps.setString(1, event.getId());
            ps.executeUpdate();
        } catch (SQLException e) {
            throw new PortException("release event reservation", e);
        }
    }

    private static String payload(Event event) {
        try {
            return JSON.writeValueAsString(event.getPayload());
        } catch (JsonProcessingException e) {
            throw new PortException("marshal payload", e);
        }
    }

    private static String status(Event event) {
        return event.getDecisionState() == null ? "" : event.getDecisionState().getStatus();
    }

    /** Binds the parameters of {@link #INSERT_VALUES}: the id, then every value. */
    private static void bind(PreparedStatement ps, Event event, String status, String payload) throws SQLException {
        ps.setString(1, event.getId());
        bindValues(ps, 2, event, status, payload);
    }

    /** Binds every column value after the id, in {@link #INSERT_COLUMNS} order; returns the next free index. */
    private static int bindValues(PreparedStatement ps, int i, Event event, String status, String payload)
            throws SQLException {
        DecisionState d = event.getDecisionState();
        ps.setString(i++, event.getSource());
        ps.setString(i++, event.getEventType());
        ps.setString(i++, event.getRepository());
        ps.setString(i++, event.getAttentionClass().isEmpty() ? "standard" : event.getAttentionClass());
        setNullable(ps, i++, status);
        setNullable(ps, i++, d == null ? "" : d.getReason());
        setNullable(ps, i++, d == null ? "" : d.getModelVersion());
        if (d != null && d.getConfidence() > 0) {
            ps.setDouble(i++, d.getConfidence());
        } else {
            ps.setNull(i++, Types.DOUBLE);
        }
        setNullable(ps, i++, d == null ? "" : d.getMatchedRule());
        ps.setString(i++, payload);
        setNullable(ps, i++, event.getDedupKey());
        setNullable(ps, i++, event.getThreadId());
        setNullable(ps, i++, event.getMergedInto());
        // An event outside an agent run stores NULL, never an empty string, exactly as Go's nullString does.
        setNullable(ps, i++, event.getTraceId());
        setNullable(ps, i++, event.getParentEventId());
        setNullable(ps, i++, event.getAgentName());
        return i;
    }

    @Override
    public boolean exists(String id) {
        try (Connection c = dataSource.getConnection();
             PreparedStatement ps = c.prepareStatement("SELECT 1 FROM events WHERE id = ?")) {
            ps.setString(1, id);
            try (ResultSet rs = ps.executeQuery()) {
                return rs.next();
            }
        } catch (SQLException e) {
            throw new PortException("check event exists", e);
        }
    }

    @Override
    public long deleteOlderThan(Instant cutoff) {
        // No tenant filter, deliberately (agents.md section 4). This is the Go service's statement; the database
        // cascades to notification_state and event_trail.
        try (Connection c = dataSource.getConnection();
             PreparedStatement ps = c.prepareStatement("DELETE FROM events WHERE created_at < ?")) {
            ps.setQueryTimeout(PURGE_TIMEOUT_SECONDS);
            ps.setTimestamp(1, Timestamp.from(cutoff));
            return ps.executeLargeUpdate();
        } catch (SQLException e) {
            throw new PortException("purge expired events", e);
        }
    }

    @Override
    public List<Event> listRecent(int limit) {
        String sql = "SELECT " + COLUMNS + " FROM events WHERE tenant_id = 'default' ORDER BY created_at DESC, id DESC LIMIT ?";
        try (Connection c = dataSource.getConnection(); PreparedStatement ps = c.prepareStatement(sql)) {
            ps.setInt(1, limit);
            try (ResultSet rs = ps.executeQuery()) {
                List<Event> events = new ArrayList<>();
                while (rs.next()) {
                    events.add(read(rs));
                }
                return events;
            }
        } catch (SQLException e) {
            throw new PortException("list events", e);
        }
    }

    private static Event read(ResultSet rs) throws SQLException {
        Map<String, Object> payload;
        try {
            payload = JSON.readValue(rs.getString("payload"), MAP);
        } catch (JsonProcessingException e) {
            throw new PortException("unmarshal payload", e);
        }
        Event event = new Event(rs.getString("id"), rs.getString("source"), rs.getString("event_type"),
                rs.getString("repository"), payload);
        event.setAttentionClass(rs.getString("attention_class"));
        event.setDedupKey(rs.getString("dedup_key"));
        event.setThreadId(rs.getString("thread_id"));
        event.setMergedInto(rs.getString("merged_into"));
        event.setCreatedAt(rs.getTimestamp("created_at").toInstant());
        event.setTraceId(rs.getString("trace_id"));
        event.setParentEventId(rs.getString("parent_event_id"));
        event.setAgentName(rs.getString("agent_name"));

        String status = rs.getString("decision_status");
        String reason = rs.getString("decision_reason");
        if (status != null || reason != null) {
            DecisionState d = new DecisionState(reason, rs.getString("decision_matched_rule"));
            d.setStatus(status);
            d.setModelVersion(rs.getString("decision_model_version"));
            d.setConfidence(rs.getDouble("decision_confidence"));
            event.setDecisionState(d);
        }
        return event;
    }

    private static void setNullable(PreparedStatement ps, int index, String value) throws SQLException {
        if (value == null || value.isEmpty()) {
            ps.setNull(index, Types.VARCHAR);
        } else {
            ps.setString(index, value);
        }
    }
}
