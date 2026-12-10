package identity;

import identity.member.MemberRepository;
import identity.member.MemberService;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.boot.ApplicationArguments;
import org.springframework.boot.ApplicationRunner;
import org.springframework.security.crypto.password.PasswordEncoder;
import org.springframework.stereotype.Component;

import java.util.Set;

/** On first start, creates one Admin so someone can grant roles. Does nothing once any member exists. */
@Component
public class BootstrapAdmin implements ApplicationRunner {

    private static final Logger log = LoggerFactory.getLogger(BootstrapAdmin.class);

    private final MemberRepository members;
    private final MemberService memberService;
    private final PasswordEncoder encoder;
    private final String email;
    private final String password;
    private final String name;

    public BootstrapAdmin(MemberRepository members, MemberService memberService, PasswordEncoder encoder,
                          @Value("${bootstrap.admin.email}") String email,
                          @Value("${bootstrap.admin.password}") String password,
                          @Value("${bootstrap.admin.name}") String name) {
        this.members = members;
        this.memberService = memberService;
        this.encoder = encoder;
        this.email = email;
        this.password = password;
        this.name = name;
    }

    @Override
    public void run(ApplicationArguments args) {
        if (members.count() > 0) {
            log.info("Members already exist, skipping bootstrap admin");
            return;
        }
        memberService.create("human", name, email, encoder.encode(password), Set.of("admin"));
        log.info("Created bootstrap admin {}", email);
    }
}