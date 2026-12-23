package identity.member;

import contracts.events.MemberDeactivated;
import contracts.events.MemberRolesChanged;
import contracts.identity.Role;
import identity.auth.SessionService;
import identity.outbox.OutboxService;
import org.springframework.data.domain.PageRequest;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.util.List;
import java.util.Set;
import java.util.UUID;

/** Changing and finding members. The access checks stay in the gRPC layer. */
@Service
public class MemberAdminService {

    private static final Set<String> PLATFORM_ROLES = Set.of("admin", "mentor", "developer");
    private static final int DEFAULT_LIMIT = 20;
    private static final int MAX_LIMIT = 50;

    public static class NotFoundException extends RuntimeException {
        public NotFoundException() { super("no such member"); }
    }

    /** The request itself is wrong. */
    public static class InvalidException extends RuntimeException {
        public InvalidException(String message) { super(message); }
    }

    /** The request is fine, but the member's state or a safety rule does not allow it. */
    public static class RuleException extends RuntimeException {
        public RuleException(String message) { super(message); }
    }

    private final MemberRepository members;
    private final MemberQueryRepository queries;
    private final OutboxService outbox;
    private final SessionService sessions;

    public MemberAdminService(MemberRepository members, MemberQueryRepository queries,
                              OutboxService outbox, SessionService sessions) {
        this.members = members;
        this.queries = queries;
        this.outbox = outbox;
        this.sessions = sessions;
    }

    /**
     * Replaces a member's platform roles and publishes member.roles_changed, in one transaction.
     * The same set again changes nothing: no new version, no event.
     */
    @Transactional
    public MemberEntity setRoles(UUID id, Set<String> roles) {
        if (!PLATFORM_ROLES.containsAll(roles)) {
            throw new InvalidException("every role must be admin, mentor or developer");
        }
        MemberEntity member = members.findById(id).orElseThrow(NotFoundException::new);
        if ("bot".equals(member.getKind())) {
            throw new InvalidException("an agent has no platform roles");
        }
        if (!member.isActive()) {
            throw new RuleException("the roles of a deactivated member cannot be changed");
        }
        if (roles.equals(member.getRoles())) {
            return member;
        }
        if (member.getRoles().contains("admin") && !roles.contains("admin") && queries.countActiveAdmins() <= 1) {
            throw new RuleException("cannot remove the last active admin");
        }
        member.replaceRoles(roles);
        members.save(member);

        List<Role> protoRoles = roles.stream().sorted().map(MemberService::toRole).toList();
        String memberId = member.getId().toString();
        long version = member.getVersion();
        outbox.add("member.roles_changed", e -> e.setMemberRolesChanged(MemberRolesChanged.newBuilder()
                .setMemberId(memberId).addAllRoles(protoRoles).setVersion(version)));
        return member;
    }

    /**
     * Deactivates a member, ends their sessions and publishes member.deactivated, in one transaction.
     * A member who is already inactive is returned unchanged, with no event.
     */
    @Transactional
    public MemberEntity deactivate(UUID id) {
        MemberEntity member = members.findById(id).orElseThrow(NotFoundException::new);
        if (!member.isActive()) {
            return member;
        }
        if (member.getRoles().contains("admin") && queries.countActiveAdmins() <= 1) {
            throw new RuleException("cannot deactivate the last active admin");
        }
        member.deactivate();
        members.save(member);
        sessions.revokeAll(member.getId());

        var summary = MemberService.toSummary(member);
        outbox.add("member.deactivated", e -> e.setMemberDeactivated(MemberDeactivated.newBuilder().setMember(summary)));
        return member;
    }

    /** Active human members whose name contains the text, ignoring case, sorted by name. role may be null. */
    @Transactional(readOnly = true)
    public List<MemberEntity> search(String query, String role, int limit) {
        int capped = limit <= 0 ? DEFAULT_LIMIT : Math.min(limit, MAX_LIMIT);
        String text = query == null ? "" : query.trim().toLowerCase();
        String pattern = "%" + text.replace("\\", "\\\\").replace("%", "\\%").replace("_", "\\_") + "%";
        PageRequest page = PageRequest.of(0, capped);
        return role == null ? queries.search(pattern, page) : queries.searchByRole(pattern, role, page);
    }
}
