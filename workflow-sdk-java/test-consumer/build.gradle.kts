plugins { java; application }
java { toolchain { languageVersion.set(JavaLanguageVersion.of(21)) } }
repositories {
    maven { url = uri(providers.gradleProperty("candidateRepository").get()) }
    mavenCentral()
}
dependencies { implementation("io.github.batnam:workflow-sdk-java:${providers.gradleProperty("sdkVersion").get()}") }
application { mainClass.set("ConsumerSmoke") }
// Exercise renewal while the only virtual-thread carrier is busy in a handler.
tasks.named<JavaExec>("run") {
    jvmArgs("-Djdk.virtualThreadScheduler.parallelism=1", "-Djdk.virtualThreadScheduler.maxPoolSize=1")
    // Check the versions resolved by a consumer without overriding the published dependencies.
    val runtime = configurations.runtimeClasspath.get().incoming.resolutionResult
    doFirst {
        val modules = runtime.allComponents.mapNotNull { it.moduleVersion }
            .associate { "${it.group}:${it.name}" to it.version }
        val expected = mapOf(
            "org.apache.kafka:kafka-clients" to "4.3.2",
            "org.xerial.snappy:snappy-java" to "1.1.10.11",
            "at.yawk.lz4:lz4-java" to "1.12.1",
            "com.github.luben:zstd-jni" to "1.6.0-3",
            "com.google.guava:guava" to "33.8.0-jre",
            "com.fasterxml.jackson.core:jackson-core" to "2.23.1",
            "com.fasterxml.jackson.core:jackson-databind" to "2.23.1",
            "io.netty:netty-codec-http2" to "4.2.22.Final",
            "io.grpc:grpc-netty-shaded" to null,
            "org.latencyutils:LatencyUtils" to null
        )
        val mismatches = expected.filter { (module, version) -> modules[module] != version }
        check(mismatches.isEmpty()) {
            mismatches.entries.joinToString("\n") { (module, version) -> "$module resolved ${modules[module]}, expected $version" }
        }
        check(modules.filterKeys { it.startsWith("io.netty:") }.values.toSet().size == 1) { "Mixed Netty versions" }
    }
}
