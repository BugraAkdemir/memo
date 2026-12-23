import 'dart:io';

import 'package:path/path.dart' as p;

bool hasSystemMarker() =>
    Platform.isLinux &&
    File(p.join(p.dirname(Platform.resolvedExecutable), 'updated-by-system'))
        .existsSync();

String environment(String name) => (Platform.environment[name] ?? '').trim();

/// Opens Memo again the way the menu does it: that also starts a Memo in the
/// background that has stopped. The port of this run may not be the next one's.
Future<void> openMemoAgain() => Process.start(
      p.join(p.dirname(Platform.resolvedExecutable), 'memo-backend'),
      ['gui'],
      mode: ProcessStartMode.detached,
    );
