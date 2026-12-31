package identity.auth;

import org.springframework.beans.factory.annotation.Value;
import org.springframework.mail.SimpleMailMessage;
import org.springframework.mail.javamail.JavaMailSender;
import org.springframework.stereotype.Component;

/** The two emails Identity sends. */
@Component
public class OtpMailer {

    private final JavaMailSender sender;
    private final String from;

    public OtpMailer(JavaMailSender sender, @Value("${mail.from}") String from) {
        this.sender = sender;
        this.from = from;
    }

    public void sendCode(String to, String code, long minutes) {
        send(to, "Your Forge verification code", "Your code is " + code + ". It expires in " + minutes
                + " minutes.\n\nIf you did not ask for it, ignore this email.");
    }

    /** Sent instead of a code, so the caller cannot tell whether an address has an account. */
    public void sendAlreadyRegistered(String to) {
        send(to, "You already have a Forge account", "Someone asked to register this address. "
                + "It already has an account, so nothing was changed.");
    }

    private void send(String to, String subject, String text) {
        SimpleMailMessage message = new SimpleMailMessage();
        message.setFrom(from);
        message.setTo(to);
        message.setSubject(subject);
        message.setText(text);
        sender.send(message);
    }
}
