package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.InboxItems.State;
import com.agentpulse.notification.application.InboxItems.TrailRow;
import com.agentpulse.notification.application.Ports.InboxStateReader;
import com.agentpulse.notification.application.Ports.PortException;

import javax.sql.DataSource;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Timestamp;
import java.time.Instant;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

/**
 * Reads what people did with events, from the {@code notification_state} and {@code event_trail} tables the Go service
 * migrates and writes. This service does not write them yet (milestone 43). All their SQL lives here.
 */
public final class InboxStateStores {
    private InboxStateStores() {}

    /** Without a database there is nothing to read, because nothing writes it in this service yet. */
    public static final class Memory implements InboxStateReader {
        @Override
        public Map<String, State> all() {
            return Map.of();
        }

        @Override
        public List<TrailRow> recentTrail(int limit) {
            return List.of();
        }
    }

    public static final class Postgres implements InboxStateReader {
        private final DataSource dataSource;

        public Postgres(DataSource dataSource) {
            this.dataSource = dataSource;
        }

        /** Keeps a query to the console workspace's events; rows of an app integration's events are never read. */
        private static String workspaceOnly(String table) {
            return "EXISTS (SELECT 1 FROM events e WHERE e.id = " + table + ".event_id AND e.tenant_id = 'default')";
        }

        @Override
        public Map<String, State> all() {
            String sql = "SELECT event_id, read_at, archived_at, deleted_at, acknowledged_at, resolved_at, "
                    + "snoozed_until, priority_override, updated_at FROM notification_state WHERE "
                    + workspaceOnly("notification_state");
            try (Connection c = dataSource.getConnection(); PreparedStatement ps = c.prepareStatement(sql);
                 ResultSet rs = ps.executeQuery()) {
                Map<String, State> states = new HashMap<>();
                while (rs.next()) {
                    String override = rs.getString("priority_override");
                    states.put(rs.getString("event_id"), new State(rs.getString("event_id"), instant(rs, "read_at"),
                            instant(rs, "archived_at"), instant(rs, "deleted_at"), instant(rs, "acknowledged_at"),
                            instant(rs, "resolved_at"), instant(rs, "snoozed_until"), override == null ? "" : override,
                            instant(rs, "updated_at")));
                }
                return states;
            } catch (SQLException e) {
                throw new PortException("list notification state", e);
            }
        }

        @Override
        public List<TrailRow> recentTrail(int limit) {
            String sql = "SELECT event_id, step, detail, at FROM event_trail WHERE " + workspaceOnly("event_trail")
                    + " ORDER BY at DESC, id DESC LIMIT ?";
            try (Connection c = dataSource.getConnection(); PreparedStatement ps = c.prepareStatement(sql)) {
                ps.setInt(1, limit);
                try (ResultSet rs = ps.executeQuery()) {
                    List<TrailRow> rows = new ArrayList<>();
                    while (rs.next()) {
                        rows.add(new TrailRow(rs.getString("event_id"), rs.getString("step"), rs.getString("detail"),
                                instant(rs, "at")));
                    }
                    return rows;
                }
            } catch (SQLException e) {
                throw new PortException("list recent trail", e);
            }
        }

        private static Instant instant(ResultSet rs, String column) throws SQLException {
            Timestamp t = rs.getTimestamp(column);
            return t == null ? null : t.toInstant();
        }
    }
}
