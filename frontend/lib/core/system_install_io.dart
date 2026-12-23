import 'dart:io';

import 'package:path/path.dart' as p;

bool hasSystemMarker() =>
    Platform.isLinux &&
    File(p.join(p.dirname(Platform.resolvedExecutable), 'updated-by-system'))
        .existsSync();
