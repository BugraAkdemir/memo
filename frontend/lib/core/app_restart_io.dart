import 'dart:io';

/// Native: quit. The OS-level entry point (desktop icon, AppImage,
/// run_memo.sh) is what starts Memo again — see RestartRequiredDialog.
void restartApp() => exit(0);

/// Native: quit with the code that asks the Linux and macOS launchers to start
/// the backend and the app again from scratch (scripts/package_linux.sh,
/// scripts/macrelease.sh). Stop the backend first.
void requestFullRestart() => exit(42);
