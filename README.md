# vi-launcher
 
A small launcher for [VIctory](https://github.com/Marvisak/VIctory) and its forks. Add the forks you want, download and build them, and start the game with any of them, all from one page in your browser.
 
No game files are included. You need your own copy of the game.
 
## Download
 
Get the latest release:
 
- **Windows:** `vi-launcher-windows.zip`
- **macOS:** `vi-launcher-macos.zip` (Apple Silicon and Intel)
> VIctory runs only on Windows (it uses Direct3D 12). On macOS, vi-launcher can manage and update forks, but it can't build them or start the game.
 
## Start
 
### Windows
 
1. Unzip everything into one folder, for example `C:\vi-launcher`.
2. Double-click `start-vi-launcher.bat`.
The control page opens in your browser. To stop vi-launcher, close its console window or press **Quit** on the page.
 
If Windows says "Windows protected your PC", click **More info**, then **Run anyway**. To avoid the warning entirely, right-click the zip before unzipping it, choose **Properties**, tick **Unblock**, and press **OK**.
 
### macOS
 
1. Keep `vi-launcher.app` and `start-vi-launcher.command` in the same folder.
2. Double-click `start-vi-launcher.command`.
The first time, macOS may say it can't verify the file. Open **System Settings → Privacy & Security** and click **Open Anyway**. You only need to do this once.
 
To skip that prompt, run the starter from Terminal instead:
 
```sh
sh /path/to/start-vi-launcher.command
```
 
## Use
 
1. **Game:** set the folder with your game files. vi-launcher finds `game_scarlett_master.exe` in it (or in its subfolders).
2. **Forks:** add a fork from the known list, paste one or more GitHub URLs, or add a fork folder that's already on your computer. Add `#branch` to a URL to use a branch other than the default.
3. **Download / Update:** clones the fork, or pulls its latest changes.
4. **Build:** runs `cargo build --release -p victory`. The previous `victory.exe` is kept as `victory.exe.previous`, and Windows Defender scans the new one.
5. **Launch:** uses the fork's own launcher script if it has one (`play-max.ps1`, `play-zm.ps1` or `play.ps1`); otherwise it runs `victory.exe` directly. Use **Warm shaders + launch** the first time you start the game with a fork.
Each fork has its own launch arguments and extra `NAME=value` settings, and can keep its own shader cache so forks don't mix their translations.
 
The game's output is shown on the page. **Stop** ends whatever is running.
 
## Requirements
 
- [Git](https://git-scm.com), to download forks
- [Rust](https://rustup.rs) and [Visual Studio Build Tools](https://visualstudio.microsoft.com/visual-cpp-build-tools/), to build forks (Windows only)
## Where things are kept
 
| | Windows | macOS |
|---|---|---|
| Settings | `vi-launcher.json` next to `vi-launcher.exe` | `~/Library/Application Support/vi-launcher` |
| Downloaded forks | `repos\` next to `vi-launcher.exe` | same folder, `repos/` |
| Shader caches | `cache\` next to `vi-launcher.exe` | same folder, `cache/` |
| Logs | `logs\` next to `vi-launcher.exe` | same folder, `logs/` |
 
## Safety
 
- vi-launcher only builds forks from source. It never downloads ready-made programs.
- Building a fork runs that fork's own build code on your computer. Only build forks you trust.
- The control page only accepts connections from your own computer, and a random code in its address stops other websites from sending it commands.
## Building vi-launcher
 
Needs Go 1.24+ and Python 3.
 
```sh
./build.sh
```
 
This creates `dist/win/vi-launcher.exe` and `dist/mac/vi-launcher.app` (a universal binary for Apple Silicon and Intel).
 
## Credits
 
Built for [VIctory](https://github.com/Marvisak/VIctory) by Marvisak and the forks based on it.
 
