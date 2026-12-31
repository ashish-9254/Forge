import com.google.protobuf.gradle.id

plugins {
	java
	id("org.springframework.boot") version "4.2.0"
	id("io.spring.dependency-management") version "1.1.7"
	id("com.google.protobuf") version "0.10.0"
}

group = "forge"
version = "0.0.1-SNAPSHOT"
val grpcVersion = "1.82.2"
val protobufVersion = "4.34.1"

java {
	toolchain {
		languageVersion = JavaLanguageVersion.of(25)
	}
}

repositories {
	mavenCentral()
}

dependencies {
	implementation("org.springframework.boot:spring-boot-starter-data-jpa")
	implementation("org.springframework.boot:spring-boot-starter-flyway")
	implementation("org.flywaydb:flyway-database-postgresql")
	implementation("io.grpc:grpc-protobuf:$grpcVersion")
	implementation("io.grpc:grpc-stub:$grpcVersion")
	implementation("com.google.protobuf:protobuf-java:$protobufVersion")
	runtimeOnly("org.postgresql:postgresql")
	testImplementation("org.springframework.boot:spring-boot-starter-data-jpa-test")
	testImplementation("org.springframework.boot:spring-boot-starter-flyway-test")
	testRuntimeOnly("org.junit.platform:junit-platform-launcher")
	runtimeOnly("io.grpc:grpc-netty-shaded:$grpcVersion")
	implementation("com.google.protobuf:protobuf-java-util:$protobufVersion")
	implementation("org.springframework.security:spring-security-crypto")
	implementation("com.nimbusds:nimbus-jose-jwt:10.9.1")
	testImplementation("org.springframework.boot:spring-boot-starter-test")
	testRuntimeOnly("org.junit.platform:junit-platform-launcher")
	implementation("org.springframework.boot:spring-boot-starter-rabbitmq")
	implementation("org.springframework.boot:spring-boot-starter-mail")
	implementation("org.springframework.amqp:spring-rabbit")
}

tasks.withType<Test> {
    useJUnitPlatform()
    systemProperty("outbox.publisher.enabled", "false")
}

sourceSets {
    main {
        proto {
            srcDir("../../contracts/proto")
            include("identity/**", "events/**")
        }
    }
}

protobuf {
    protoc { artifact = "com.google.protobuf:protoc:$protobufVersion" }
    plugins {
        id("grpc") { artifact = "io.grpc:protoc-gen-grpc-java:$grpcVersion" }
    }
    generateProtoTasks {
        all().forEach { task ->
            task.plugins { maybeCreate("grpc") }
        }
    }
}
