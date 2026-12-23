# Identity (Java). Build from the repo root, because the proto classes are generated from contracts/:
#   docker compose build identity

FROM eclipse-temurin:25-jdk AS build
WORKDIR /src/services/identity
COPY contracts /src/contracts
COPY services/identity ./
# Tests need a database, so they run outside the image build.
RUN chmod +x gradlew \
 && ./gradlew bootJar --no-daemon -x test \
 && mkdir /out \
 && cp "$(ls build/libs/*.jar | grep -v -- '-plain.jar' | head -n 1)" /out/identity.jar

FROM eclipse-temurin:25-jre
RUN useradd --system --uid 10001 --no-create-home forge
COPY --from=build /out/identity.jar /app/identity.jar
USER forge
ENV JAVA_TOOL_OPTIONS="-XX:MaxRAMPercentage=75"
EXPOSE 9001
ENTRYPOINT ["java", "-jar", "/app/identity.jar"]
