# hearth-dss-test: the European Commission's DSS library as an independent
# validator of Hearth's signed PDFs (test-only; never deployed). Built by
# build.sh, run by validate.sh with --network none.
#
# Two stages so the runtime image carries only a JRE, the compiled Validate
# class and the DSS jars, not Maven. Base images are pinned by tag and digest;
# DSS is pinned in pom.xml. The Maven repository sits in a BuildKit cache mount
# so a rebuild after editing Validate.java does not download everything again.
FROM maven:3.9.16-eclipse-temurin-21-noble@sha256:99e61abcff91a9b1333463bd8451fb18495d6eba9250ac66a338b518f8278320 AS build
WORKDIR /build
COPY pom.xml .
COPY Validate.java src/main/java/Validate.java
RUN --mount=type=cache,id=hearth-dss-m2,target=/root/.m2 \
    MAVEN_OPTS="-Xmx1g" mvn -q -B package

FROM eclipse-temurin:21.0.13_9-jre-noble@sha256:b4f9d2a0bc273417cf5219b7b832bbf0493ed500b7b57d5001d9f83374659060
WORKDIR /app
COPY --from=build /build/target/lib/ lib/
COPY --from=build /build/target/dss-validate.jar .
# Small heap: one PDF at a time. DSS logs only warnings (to stderr).
# Runs as an unprivileged user.
USER 65534:65534
ENTRYPOINT ["java", "-Xmx512m", "-Dorg.slf4j.simpleLogger.defaultLogLevel=warn", "-cp", "/app/dss-validate.jar:/app/lib/*", "Validate"]
