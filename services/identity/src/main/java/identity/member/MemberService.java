package identity.member;

import contracts.events.MemberCreated;
import contracts.identity.Member;
import contracts.identity.MemberKind;
import contracts.identity.MemberSummary;
import contracts.identity.Role;
import identity.outbox.OutboxService;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.util.Collection;
import java.util.List;
import java.util.Optional;
import java.util.Set;
import java.util.UUID;

@Service
public class MemberService {

    private final MemberRepository members;
    private final OutboxService outbox;

    public MemberService(MemberRepository members, OutboxService outbox) {
        this.members = members;
        this.outbox = outbox;
    }

    /** Saves the member and its member.created event in one transaction. */
    @Transactional
    public MemberEntity create(String kind, String displayName, String email,
                               String passwordHash, Set<String> roles) {
        MemberEntity member = new MemberEntity(kind, displayName, email, passwordHash);
        roles.forEach(member::grantRole);
        members.save(member);

        MemberSummary summary = toSummary(member);
        outbox.add("member.created", e -> e.setMemberCreated(
                MemberCreated.newBuilder().setMember(summary)));
        return member;
    }

    @Transactional(readOnly = true)
    public Optional<MemberEntity> find(UUID id) {
        return members.findById(id);
    }

    /** Unknown ids are simply missing from the result. */
    @Transactional(readOnly = true)
    public List<MemberEntity> findAll(Collection<UUID> ids) {
        return members.findAllById(ids);
    }

    /** The small shape other services cache. Never includes email or roles. */
    public static MemberSummary toSummary(MemberEntity m) {
        return MemberSummary.newBuilder()
                .setId(m.getId().toString())
                .setDisplayName(m.getDisplayName())
                .setAvatarUrl(m.getAvatarUrl() == null ? "" : m.getAvatarUrl())
                .setActive(m.isActive())
                .setKind("bot".equals(m.getKind()) ? MemberKind.MEMBER_KIND_BOT : MemberKind.MEMBER_KIND_HUMAN)
                .setVersion(m.getVersion())
                .build();
    }

    /** The full record. Email and Channel i id are included only when includePrivate is true. */
    public static Member toMember(MemberEntity m, boolean includePrivate) {
        Member.Builder builder = Member.newBuilder().setSummary(toSummary(m));
        m.getRoles().stream().sorted().map(MemberService::toRole).forEach(builder::addRoles);
        if (includePrivate) {
            if (m.getEmail() != null) builder.setEmail(m.getEmail());
            if (m.getChanneliId() != null) builder.setChanneliId(m.getChanneliId());
        }
        return builder.build();
    }

    static Role toRole(String role) {
        return switch (role) {
            case "admin" -> Role.ROLE_ADMIN;
            case "mentor" -> Role.ROLE_MENTOR;
            case "developer" -> Role.ROLE_DEVELOPER;
            default -> throw new IllegalStateException("unknown role in database: " + role);
        };
    }
}