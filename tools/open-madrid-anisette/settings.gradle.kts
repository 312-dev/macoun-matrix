pluginManagement {
    repositories {
        mavenCentral()
        gradlePluginPortal()
    }
}

dependencyResolutionManagement {
    repositories {
        mavenCentral()
        // Open Madrid publishes tagged builds through JitPack only.
        maven("https://jitpack.io")
    }
}

rootProject.name = "open-madrid-anisette"
