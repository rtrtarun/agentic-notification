package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Leases;
import com.agentpulse.notification.application.Ports.PortException;

import javax.sql.DataSource;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.time.Duration;

/**
 * Keeps the leases in the {@code schedule_leases} table. The Go service makes the table and also uses it. All times
 * come from the database clock. The statements are the same as in Go. Thus the two services obey one lease.
 */
public final class ScheduleLeases implements Leases {
    private static final int TIMEOUT_SECONDS = 5;

    private final DataSource dataSource;

    public ScheduleLeases(DataSource dataSource) {
        this.dataSource = dataSource;
    }

    @Override
    public boolean acquire(String name, String holder, Duration ttl, Duration minGap) {
        String sql = "INSERT INTO schedule_leases (name, holder, lease_until, last_run_at, updated_at) "
                + "VALUES (?, ?, NOW() + make_interval(secs => ?), NOW(), NOW()) "
                + "ON CONFLICT (name) DO UPDATE SET holder = EXCLUDED.holder, lease_until = EXCLUDED.lease_until, "
                + "last_run_at = EXCLUDED.last_run_at, updated_at = EXCLUDED.updated_at "
                + "WHERE schedule_leases.lease_until <= NOW() AND schedule_leases.last_run_at <= NOW() - make_interval(secs => ?) "
                + "RETURNING name";
        try (Connection c = dataSource.getConnection(); PreparedStatement ps = c.prepareStatement(sql)) {
            ps.setQueryTimeout(TIMEOUT_SECONDS);
            ps.setString(1, name);
            ps.setString(2, holder);
            ps.setDouble(3, ttl.toMillis() / 1000.0);
            ps.setDouble(4, minGap.toMillis() / 1000.0);
            try (ResultSet rs = ps.executeQuery()) {
                return rs.next();
            }
        } catch (SQLException e) {
            throw new PortException("acquire schedule lease " + name + ": " + e.getMessage(), e);
        }
    }

    @Override
    public void release(String name, String holder) {
        try (Connection c = dataSource.getConnection(); PreparedStatement ps = c.prepareStatement(
                "UPDATE schedule_leases SET holder = '', lease_until = NOW(), updated_at = NOW() WHERE name = ? AND holder = ?")) {
            ps.setQueryTimeout(TIMEOUT_SECONDS);
            ps.setString(1, name);
            ps.setString(2, holder);
            ps.executeUpdate();
        } catch (SQLException e) {
            throw new PortException("release schedule lease " + name + ": " + e.getMessage(), e);
        }
    }
}
