# Android constructs these manifest components and invokes their callbacks.
-keep class com.openatx.xtest.popup.PopupLauncherActivity { public <init>(); }
-keep class com.openatx.xtest.popup.OverlayService { public <init>(); }
-keep class com.openatx.xtest.popup.PackageMetadataProvider { public <init>(); }
-dontobfuscate
-keepattributes SourceFile,LineNumberTable
