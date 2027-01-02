package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Accounts.AccountException;
import com.agentpulse.notification.application.Accounts.AuditEntry;
import com.agentpulse.notification.application.Accounts.Session;
import com.agentpulse.notification.application.Accounts.Store;
import com.agentpulse.notification.application.Accounts.User;

import java.time.Instant;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;

/** The in-process account store, used without a database and in tests. Safe for concurrent use. */
public final class MemoryAccountStore implements Store {
    private static final int MAX_AUDIT = 5000;

    private final Map<String, User> users = new HashMap<>();
    private final Map<String, Session> sessions = new HashMap<>();
    private final List<AuditEntry> audit = new ArrayList<>();
    private final Map<List<String>, String> identities = new HashMap<>(); // (issuer, subject) to user id

    @Override
    public synchronized void createUser(User user) {
        for (User other : users.values()) {
            if (other.email().equals(user.email())) {
                throw new AccountException(AccountException.Kind.EMAIL_TAKEN, "an account with that email already exists");
            }
        }
        users.put(user.id(), user);
    }

    @Override
    public synchronized Optional<User> userById(String id) {
        return Optional.ofNullable(users.get(id));
    }

    @Override
    public synchronized Optional<User> userByEmail(String email) {
        return users.values().stream().filter(u -> u.email().equals(email)).findFirst();
    }

    @Override
    public synchronized Optional<User> userByIdentity(String issuer, String subject) {
        return Optional.ofNullable(identities.get(List.of(issuer, subject))).map(users::get);
    }

    @Override
    public synchronized void linkIdentity(String userId, String issuer, String subject) {
        identities.put(List.of(issuer, subject), userId);
    }

    @Override
    public synchronized List<User> listUsers() {
        return users.values().stream().sorted(Comparator.comparing(User::email)).toList();
    }

    @Override
    public synchronized void updateUser(User user) {
        User old = existing(user.id());
        users.put(user.id(), verified(user, old.emailVerified()));
    }

    @Override
    public synchronized void setEmailVerified(String userId) {
        users.put(userId, verified(existing(userId), true));
    }

    @Override
    public synchronized void clearPassword(String userId) {
        User u = existing(userId);
        users.put(userId, new User(u.id(), u.email(), u.name(), u.role(), "", u.disabled(), u.status(),
                u.createdAt(), u.emailVerified()));
    }

    private User existing(String id) {
        User user = users.get(id);
        if (user == null) {
            throw new AccountException(AccountException.Kind.NOT_FOUND, "not found");
        }
        return user;
    }

    private static User verified(User u, boolean emailVerified) {
        return new User(u.id(), u.email(), u.name(), u.role(), u.passwordHash(), u.disabled(), u.status(),
                u.createdAt(), emailVerified);
    }

    @Override
    public synchronized int countUsers() {
        return users.size();
    }

    @Override
    public synchronized int countActiveAdmins() {
        return (int) users.values().stream().filter(u -> "admin".equals(u.role()) && u.active()).count();
    }

    @Override
    public synchronized void createSession(Session session) {
        sessions.put(session.hash(), session);
    }

    @Override
    public synchronized Optional<Session> sessionByHash(String hash) {
        return Optional.ofNullable(sessions.get(hash));
    }

    @Override
    public synchronized void deleteSession(String hash) {
        sessions.remove(hash);
    }

    @Override
    public synchronized void deleteUserSessions(String userId) {
        sessions.values().removeIf(s -> s.userId().equals(userId));
    }

    @Override
    public synchronized void deleteExpiredSessions(Instant now) {
        sessions.values().removeIf(s -> !s.expiresAt().isAfter(now));
    }

    @Override
    public synchronized void addAudit(AuditEntry entry) {
        audit.add(entry);
        if (audit.size() > MAX_AUDIT) {
            audit.subList(0, audit.size() - MAX_AUDIT).clear();
        }
    }

    @Override
    public synchronized List<AuditEntry> listAudit(int limit) {
        List<AuditEntry> out = new ArrayList<>(audit);
        java.util.Collections.reverse(out);
        return limit > 0 && out.size() > limit ? new ArrayList<>(out.subList(0, limit)) : out;
    }
}
