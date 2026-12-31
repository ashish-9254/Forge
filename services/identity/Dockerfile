# Identity (Java). Build from the repo root, because the proto classes are generated from contracts/:
#   docker compose build identity

# This image already has Gradle, so the build does not download it. Keep the version in step with
# gradle/wrapper/gradle-wrapper.properties.
FROM gradle:9.9.3-jdk25 AS build
USER root
ENV GRADLE_USER_HOME=/cache/gradle
WORKDIR /src/services/identity
COPY contracts /src/contracts
COPY services/identity ./
# Tests need a database, so they run outside the image build.
RUN --mount=type=cache,target=/cache/gradle \
    gradle bootJar --no-daemon -x test \
 && mkdir /out \
 && cp "$(ls build/libs/*.jar | grep -v -- '-plain.jar' | head -n 1)" /out/identity.jar

FROM eclipse-temurin:25-jre
RUN useradd --system --uid 10001 --no-create-home forge
COPY --from=build /out/identity.jar /app/identity.jar
USER forge
ENV JAVA_TOOL_OPTIONS="-XX:MaxRAMPercentage=75"
EXPOSE 9001
ENTRYPOINT ["java", "-jar", "/app/identity.jar"]
