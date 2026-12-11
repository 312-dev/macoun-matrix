plugins {
    kotlin("jvm") version "2.3.20"
    application
}

// Open Madrid (Apache-2.0, https://github.com/fenleon/open-madrid): the clean-room
// ClearADI provisioning and OTP. Pinned to a tag; JitPack builds tags on demand.
val openMadrid = "v0.2.0"

dependencies {
    implementation("com.github.fenleon.open-madrid:registration:$openMadrid")
    implementation("com.github.fenleon.open-madrid:ids:$openMadrid")
    implementation("com.github.fenleon.open-madrid:codec:$openMadrid")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-core:1.10.2")
    implementation("org.jetbrains.kotlinx:kotlinx-serialization-json:1.7.3")
}

kotlin {
    jvmToolchain(21)
}

application {
    mainClass.set("dev.macoun.anisette.MainKt")
    applicationName = "open-madrid-anisette"
}
