package identity.outbox;

import org.springframework.amqp.core.TopicExchange;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;

@Configuration
public class RabbitConfig {

    /** The one exchange every service publishes to. Consumers own their queues and bind to the keys they need. */
    @Bean
    TopicExchange forgeEvents() {
        return new TopicExchange(OutboxPublisher.EXCHANGE, true, false);
    }
}