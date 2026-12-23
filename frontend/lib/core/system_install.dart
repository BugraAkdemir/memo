import 'package:flutter/foundation.dart' show visibleForTesting;

import 'system_install_stub.dart'
    if (dart.library.io) 'system_install_io.dart' as platform;

final bool _marker = platform.hasSystemMarker();

@visibleForTesting
bool? debugPartOfSystem;

/// Whether the operating system brought this Memo (the Hale image, a
/// distribution's package). It says so with an empty file `updated-by-system`
/// beside the program, see internal/updater/system.go.
///
/// The system then looks after the program, its updates and the `memo` command,
/// Memo keeps working when its window is closed, and the desktop itself shows
/// what Memo does. So the window offers no uninstalling, no tray icon and no
/// mascot.
bool get partOfSystem => debugPartOfSystem ?? _marker;

@visibleForTesting
String? debugMemoHere;

/// Where this person's Memo answers. Two people who use the computer at the same
/// time each have a Memo, so the port is not always the usual one; `memo gui`
/// knows it and starts the window with it (cli_system.go). Empty anywhere else.
String get memoHere =>
    debugMemoHere ?? (partOfSystem ? platform.environment('MEMO_BACKEND_URL') : '');
