import com.google.protobuf.gradle.*
import com.vanniktech.maven.publish.SonatypeHost

plugins {
    java
    `java-library`
    id("com.google.protobuf") version "0.9.4"
    id("checkstyle")
    id("com.vanniktech.maven.publish") version "0.30.0"
}

group = "io.github.batnam"
version = providers.gradleProperty("version").getOrElse("1.1.3")

java {
    toolchain {
        languageVersion.set(JavaLanguageVersion.of(21))
    }
}

// ──────────────────────────────────────────────────────────────────────────────
// Dependency versions
// ──────────────────────────────────────────────────────────────────────────────
val grpcVersion = "1.86.0"
val nettyVersion = "4.2.22.Final"
val protobufVersion = "4.30.2"
val jacksonVersion = "2.23.1"
val micrometerVersion = "1.17.4"
val junitVersion = "5.11.4"
val assertjVersion = "3.27.7"
val mockitoVersion = "5.15.2"

// ──────────────────────────────────────────────────────────────────────────────
// Banned coordinates — fail the build if any of these appear transitively
// ──────────────────────────────────────────────────────────────────────────────
configurations.all {
    resolutionStrategy {
        eachDependency {
            val banned = listOf(
                "org.flowable",
                "org.camunda",
                "io.camunda",
                "io.zeebe",
                "org.springframework",
                "org.springframework.boot"
            )
            if (banned.any { requested.group.startsWith(it) }) {
                throw GradleException(
                    "Banned dependency: ${requested.group}:${requested.name}. " +
                    "This SDK must not import Flowable, Camunda, Zeebe, or Spring."
                )
            }
        }
    }
}

repositories {
    mavenCentral()
}

dependencies {
    // gRPC
    api("io.grpc:grpc-api:$grpcVersion")
    implementation("io.grpc:grpc-protobuf:$grpcVersion")
    implementation("io.grpc:grpc-stub:$grpcVersion")
    compileOnly("org.apache.tomcat:annotations-api:6.0.53") // javax.annotation for generated stubs

    // The shaded transport embeds Netty 4.2.17. Publish patched versions for both Maven and Gradle.
    runtimeOnly("io.grpc:grpc-netty:$grpcVersion")
    runtimeOnly("io.netty:netty-codec-http2:$nettyVersion")
    runtimeOnly("io.netty:netty-handler-proxy:$nettyVersion")
    runtimeOnly("io.netty:netty-transport-native-unix-common:$nettyVersion")

    // Protobuf and gRPC both request older Guava versions.
    implementation("com.google.protobuf:protobuf-java:$protobufVersion")
    implementation("com.google.protobuf:protobuf-java-util:$protobufVersion")
    implementation("com.google.guava:guava:33.8.0-jre")

    // Kafka includes patched Snappy but still requests older LZ4 and Zstandard.
    implementation("org.apache.kafka:kafka-clients:4.3.2")
    runtimeOnly("at.yawk.lz4:lz4-java:1.12.1")
    runtimeOnly("com.github.luben:zstd-jni:1.6.0-3")

    // JSON
    implementation("com.fasterxml.jackson.core:jackson-databind:$jacksonVersion")
    implementation("com.fasterxml.jackson.datatype:jackson-datatype-jsr310:$jacksonVersion")

    // Metrics
    api("io.micrometer:micrometer-core:$micrometerVersion")

    // Test
    testImplementation(platform("org.junit:junit-bom:$junitVersion"))
    testImplementation("org.junit.jupiter:junit-jupiter")
    testImplementation("org.assertj:assertj-core:$assertjVersion")
    testImplementation("org.mockito:mockito-core:$mockitoVersion")
    testImplementation("org.mockito:mockito-junit-jupiter:$mockitoVersion")
    testRuntimeOnly("org.junit.platform:junit-platform-launcher")
    testImplementation("io.grpc:grpc-inprocess:$grpcVersion")
    testImplementation("org.wiremock:wiremock-jetty12:3.13.3")
    testImplementation("com.github.jknack:handlebars:4.6.1")
}

// ──────────────────────────────────────────────────────────────────────────────
// Protobuf / gRPC code generation
// ──────────────────────────────────────────────────────────────────────────────
protobuf {
    protoc {
        artifact = "com.google.protobuf:protoc:$protobufVersion"
    }
    plugins {
        id("grpc") {
            artifact = "io.grpc:protoc-gen-grpc-java:$grpcVersion"
        }
    }
    generateProtoTasks {
        all().forEach {
            it.plugins {
                id("grpc")
            }
        }
    }
}

// Point protoc at the shared proto directory
sourceSets {
    main {
        proto {
            srcDir("../proto")
        }
        java {
            srcDir("build/generated/source/proto/main/java")
            srcDir("build/generated/source/proto/main/grpc")
        }
    }
}

// Avoid duplicate-entry errors in sourcesJar/javadocJar because the protobuf
// plugin auto-registers the generated source directories that we also list above
tasks.withType<org.gradle.jvm.tasks.Jar>().configureEach {
    duplicatesStrategy = DuplicatesStrategy.EXCLUDE
    isPreserveFileTimestamps = false
    isReproducibleFileOrder = true
    onlyIf { !providers.gradleProperty("verifiedCandidate").isPresent }
}

// ──────────────────────────────────────────────────────────────────────────────
// Checkstyle
// ──────────────────────────────────────────────────────────────────────────────
checkstyle {
    toolVersion = "10.21.1"
    configFile = file("config/checkstyle/checkstyle.xml")
}

tasks.withType<Checkstyle> {
    enabled = false
}

// ──────────────────────────────────────────────────────────────────────────────
// Tests
// ──────────────────────────────────────────────────────────────────────────────
tasks.test {
    useJUnitPlatform()
}

// ──────────────────────────────────────────────────────────────────────────────
// Publishing — Maven Central via Sonatype Central Portal
// ──────────────────────────────────────────────────────────────────────────────
mavenPublishing {
    publishToMavenCentral(SonatypeHost.CENTRAL_PORTAL)
    if (!providers.gradleProperty("unsignedCandidate").isPresent) signAllPublications()

    coordinates("io.github.batnam", "workflow-sdk-java", version.toString())

    pom {
        name.set("workflow-sdk-java")
        description.set("Java SDK for the Rochallor workflow engine")
        url.set("https://github.com/batnam/rochallor-engine")
        licenses {
            license {
                name.set("Apache License, Version 2.0")
                url.set("https://www.apache.org/licenses/LICENSE-2.0")
            }
        }
        developers {
            developer {
                id.set("batnam")
                name.set("batnam")
                url.set("https://github.com/batnam")
            }
        }
        scm {
            url.set("https://github.com/batnam/rochallor-engine")
            connection.set("scm:git:git://github.com/batnam/rochallor-engine.git")
            developerConnection.set("scm:git:ssh://git@github.com/batnam/rochallor-engine.git")
        }
    }
}

// Local unsigned Maven repository used by external consumer and E2E verification.
publishing {
    repositories {
        maven {
            name = "Candidate"
            url = layout.buildDirectory.dir("candidate-repository").get().asFile.toURI()
        }
    }
}

// Publish signs the restored, verified bytes; it does not regenerate their JAR,
// POM or Gradle module metadata. scripts/verify-package.py --restore checks them.
tasks.withType<org.gradle.api.publish.maven.tasks.GenerateMavenPom>().configureEach {
    onlyIf { !providers.gradleProperty("verifiedCandidate").isPresent }
}
tasks.withType<org.gradle.api.publish.tasks.GenerateModuleMetadata>().configureEach {
    onlyIf { !providers.gradleProperty("verifiedCandidate").isPresent }
}
