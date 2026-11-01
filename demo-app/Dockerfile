# syntax=docker/dockerfile:1
# Builds our SDK first (it isn't on Maven Central yet), then the demo app with it.
# The SDK folder comes in as a second build context named "sdk" (see docker-compose.yml).
FROM maven:3.9.9-eclipse-temurin-21 AS build

WORKDIR /sdk
COPY --from=sdk pom.xml .
COPY --from=sdk src ./src
# The cache mount keeps downloaded libraries between builds, so rebuilds are fast.
RUN --mount=type=cache,target=/root/.m2 mvn -q -B install -DskipTests

WORKDIR /app
COPY pom.xml .
COPY src ./src
RUN --mount=type=cache,target=/root/.m2 mvn -q -B package -DskipTests

# Only the Java runtime and the jar go into the final image.
FROM eclipse-temurin:21-jre-alpine
RUN addgroup -S app && adduser -S app -G app
WORKDIR /app
COPY --from=build /app/target/demo-app-0.0.1-SNAPSHOT.jar app.jar
USER app
EXPOSE 8085
ENTRYPOINT ["java", "-jar", "/app/app.jar"]
