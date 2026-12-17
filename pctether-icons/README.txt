PCTether icon set
ANDROID (Android Studio project):
  1. Copy the folders inside android/res/ into app/src/main/res/ (merge with existing mipmap folders).
  2. In AndroidManifest.xml, inside <application>, set:
       android:icon="@mipmap/ic_launcher"
       android:roundIcon="@mipmap/ic_launcher_round"
  3. Play Store icon (only for uploading to Play Console): android/playstore/ic_launcher-playstore.png
WINDOWS: windows/pctether.ico  (contains 16,24,32,48,64,128,256 px). Use it as the exe/shortcut icon.
LINUX:   linux/icons/hicolor/<size>/apps/pctether.png and linux/pctether.svg
         copy to ~/.local/share/icons/hicolor/ ; copy pctether.desktop to ~/.local/share/applications/
SOURCE:  source/icon.svg (full icon), source/icon-foreground.svg (foreground layer only)
Colours: gradient #1E88E5 -> #00BFA5, white symbol. App name used: PCTether.
