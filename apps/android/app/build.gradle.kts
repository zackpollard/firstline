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
        versionCode = 1
        versionName = "1.0"
    }
    buildTypes {
        release {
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
