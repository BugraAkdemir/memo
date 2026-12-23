import 'dart:async';
import 'dart:io';

import 'package:flutter/foundation.dart' show debugPrint;

import 'system_install.dart';
import 'system_install_io.dart';

/// Native: quit. The OS-level entry point (desktop icon, AppImage,
/// run_memo.sh) is what starts Memo again — see RestartRequiredDialog. A Memo
/// that came with the system opens again by itself.
void restartApp() {
  if (!partOfSystem) exit(0);
  // The new window needs far longer to open than this one to go, so it does not
  // find this one and come to its front instead.
  unawaited(openMemoAgain()
      .catchError((Object e) => debugPrint('restart: $e'))
      .whenComplete(() => exit(0)));
}

/// Native: quit with the code that asks the Linux and macOS launchers to start
/// the backend and the app again from scratch (scripts/package_linux.sh,
/// scripts/macrelease.sh). Stop the backend first.
void requestFullRestart() => exit(42);
