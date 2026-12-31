package identity.auth;

import identity.member.MemberEntity;
import identity.member.MemberRepository;
import identity.member.MemberService;
import identity.outbox.OutboxRepository;
import org.junit.jupiter.api.Test;
import org.mockito.ArgumentCaptor;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.mail.MailSendException;
import org.springframework.security.crypto.password.PasswordEncoder;
import org.springframework.test.context.bean.override.mockito.MockitoBean;
import org.springframework.transaction.annotation.Transactional;

import java.util.Set;
import java.util.UUID;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.anyLong;
import static org.mockito.ArgumentMatchers.eq;
import static org.mockito.Mockito.atLeastOnce;
import static org.mockito.Mockito.doNothing;
import static org.mockito.Mockito.doThrow;
import static org.mockito.Mockito.never;
import static org.mockito.Mockito.verify;

// Needs the identity database running. Rolled back after each test. No mail is sent.
@SpringBootTest(properties = "grpc.port=0")
@Transactional
class RegistrationServiceTest {

    private static final String PASSWORD = "correct-horse";

    @Autowired RegistrationService registration;
    @Autowired LoginService login;
    @Autowired MemberRepository members;
    @Autowired MemberService memberService;
    @Autowired OutboxRepository outbox;
    @Autowired PasswordEncoder encoder;
    @MockitoBean OtpMailer mailer;

    private static String address() {
        return "otp-" + UUID.randomUUID() + "@forge.local";
    }

    private String codeSentTo(String email) {
        ArgumentCaptor<String> code = ArgumentCaptor.forClass(String.class);
        verify(mailer, atLeastOnce()).sendCode(eq(email), code.capture(), anyLong());
        return code.getValue();
    }

    private static String not(String code) {
        return code.equals("000000") ? "111111" : "000000";
    }

    private long events(String type, MemberEntity member) {
        String id = member.getId().toString();
        return outbox.findAll().stream()
                .filter(e -> e.getType().equals(type) && e.getPayload().contains(id))
                .count();
    }

    @Test
    void aRegistrationIsNotAMemberUntilTheCodeIsVerified() {
        String email = address();
        registration.register("  " + email.toUpperCase() + " ", PASSWORD, "New Person");

        MemberEntity member = members.findByEmail(email).orElseThrow();
        assertTrue(member.isPending());
        assertEquals(0, events("member.created", member));
        assertThrows(LoginService.InvalidCredentialsException.class, () -> login.login(email, PASSWORD));

        String code = codeSentTo(email);
        SessionService.Session session = registration.verify(email, code, PASSWORD);

        assertEquals(member.getId(), session.member().getId());
        assertTrue(session.member().isActive());
        assertEquals(Set.of(), session.member().getRoles());
        assertEquals(1, events("member.created", member));
        login.login(email, PASSWORD);
        assertThrows(RegistrationService.InvalidCodeException.class,
                () -> registration.verify(email, code, PASSWORD));
    }

    @Test
    void aCodeAllowsFiveTries() {
        String email = address();
        registration.register(email, PASSWORD, "Guessed");
        String code = codeSentTo(email);

        for (int i = 0; i < RegistrationService.MAX_ATTEMPTS; i++) {
            assertThrows(RegistrationService.InvalidCodeException.class,
                    () -> registration.verify(email, not(code), PASSWORD));
        }
        assertThrows(RegistrationService.InvalidCodeException.class,
                () -> registration.verify(email, code, PASSWORD));
    }

    @Test
    void someoneElsesRegistrationCannotPlantTheirPassword() {
        String email = address();
        registration.register(email, PASSWORD, "Owner");
        registration.forgetSent(email);
        registration.register(email, "attackers-password", "Attacker");
        String code = codeSentTo(email);

        // The owner types the code from the second mail with their own password.
        assertThrows(RegistrationService.InvalidCodeException.class,
                () -> registration.verify(email, code, PASSWORD));

        registration.forgetSent(email);
        registration.register(email, PASSWORD, "Owner");
        registration.verify(email, codeSentTo(email), PASSWORD);
        login.login(email, PASSWORD);
    }

    @Test
    void anExistingAccountGetsNoCodeAndTheSameAnswer() {
        String email = address();
        memberService.create("human", "Old Hand", email, encoder.encode(PASSWORD), Set.of("developer"));

        registration.register(email, "another-password", "Impostor");

        verify(mailer).sendAlreadyRegistered(email);
        verify(mailer, never()).sendCode(eq(email), any(), anyLong());
        login.login(email, PASSWORD);
    }

    @Test
    void aSecondMailWithinAMinuteIsRefused() {
        String email = address();
        registration.register(email, PASSWORD, "Eager");
        assertThrows(RegistrationService.TooManyException.class,
                () -> registration.register(email, PASSWORD, "Eager"));
    }

    @Test
    void badInputIsRefused() {
        assertThrows(RegistrationService.InvalidException.class,
                () -> registration.register("no-at-sign", PASSWORD, "Name"));
        assertThrows(RegistrationService.InvalidException.class,
                () -> registration.register(address(), "short", "Name"));
        assertThrows(RegistrationService.InvalidException.class,
                () -> registration.register(address(), "x".repeat(73), "Name"));
        assertThrows(RegistrationService.InvalidException.class,
                () -> registration.register(address(), PASSWORD, "   "));
    }

    @Test
    void afterAMailFailureTheCallerMayTryAgainAtOnce() {
        String email = address();
        doThrow(new MailSendException("down")).when(mailer).sendCode(any(), any(), anyLong());
        assertThrows(RegistrationService.MailFailedException.class,
                () -> registration.register(email, PASSWORD, "Unlucky"));

        doNothing().when(mailer).sendCode(any(), any(), anyLong());
        registration.register(email, PASSWORD, "Unlucky");
    }

    @Test
    void aMemberWithoutAnEmailLoginCanAddOne() {
        MemberEntity member = memberService.create("human", "No Email", null, null, Set.of("developer"));
        String email = address();

        registration.addEmail(member.getId(), email, PASSWORD);
        registration.verify(email, codeSentTo(email), PASSWORD);

        assertEquals(email, members.findById(member.getId()).orElseThrow().getEmail());
        assertEquals(1, events("member.updated", member));
        assertEquals(member.getId(), login.login(email, PASSWORD).member().getId());
        assertThrows(RegistrationService.RuleException.class,
                () -> registration.addEmail(member.getId(), address(), PASSWORD));
    }

    @Test
    void addingAnEmailTakesItFromAnUnverifiedRegistration() {
        String email = address();
        registration.register(email, "squatter-password", "Squatter");
        registration.forgetSent(email);
        MemberEntity member = memberService.create("human", "Owner", null, null, Set.of());

        registration.addEmail(member.getId(), email, PASSWORD);
        registration.verify(email, codeSentTo(email), PASSWORD);

        assertEquals(member.getId(), login.login(email, PASSWORD).member().getId());
        assertFalse(members.findByEmail(email).orElseThrow().isPending());
    }
}
