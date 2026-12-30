import java.util.Properties

plugins {
    alias(libs.plugins.android)
    alias(libs.plugins.compose)
    alias(libs.plugins.serialization)
}

android {
    namespace = "firstline.app"
    compileSdk { version = release(37) { minorApiLevel = 1 } }
    defaultConfig {
        applicationId = providers.gradleProperty("appId").get()
        // Expedited work, which keeps the app awake for a page, came with Android 12.
        minSdk = 31
        targetSdk = 36
        versionCode = providers.gradleProperty("versionCode").orElse("1").get().toInt()
        versionName = providers.gradleProperty("versionName").orElse("dev").get()
    }
    val keys = providers.gradleProperty("ANDROID_KEYS").orElse(providers.environmentVariable("ANDROID_KEYS"))
    val signing = keys.orNull?.let {
        val folder = rootProject.file(it)
        val key = Properties()
        folder.resolve("key.properties").reader().use { key.load(it) }
        signingConfigs.create("release") {
            storeFile = folder.resolve(key.getProperty("storeFile"))
            keyAlias = key.getProperty("keyAlias")
            storePassword = key.getProperty("storePassword")
            keyPassword = key.getProperty("keyPassword")
        }
    }
    buildTypes {
        debug {
            applicationIdSuffix = ".debug"
        }
        release {
            signingConfig = signing
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"))
        }
    }
    buildFeatures {
        compose = true
        buildConfig = true
    }
    // It lists the dependencies in a block that only Google can read, which F-Droid doesn't take.
    dependenciesInfo {
        includeInApk = false
        includeInBundle = false
    }
    lint {
        warningsAsErrors = true
        // New versions of libraries are nothing that should fail a build.
        disable += listOf("GradleDependency", "NewerVersionAvailable", "AndroidGradlePluginVersion", "OldTargetApi")
    }
    testOptions.unitTests.all {
        it.inputs.dir(rootDir.resolve("../contract"))
        it.systemProperty("contract", rootDir.resolve("../contract").path)
    }
}

kotlin {
    compilerOptions.allWarningsAsErrors = true
}

dependencies {
    implementation(libs.unifiedpush)
    implementation(libs.unifiedpush.google)
    implementation(libs.serialization)
    implementation(libs.coroutines)
    implementation(libs.core)
    implementation(libs.activity)
    implementation(platform(libs.compose.bom))
    implementation(libs.material)
    implementation(libs.lifecycle)
    implementation(libs.camera.camera2)
    implementation(libs.camera.lifecycle)
    implementation(libs.camera.compose)
    implementation(libs.zxing)
    testImplementation(libs.junit)
    testImplementation(libs.coroutines.test)
}
