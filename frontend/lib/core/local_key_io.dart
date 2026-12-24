import 'dart:io';

import 'package:path/path.dart' as p;
import 'package:web_socket_channel/io.dart';
import 'package:web_socket_channel/web_socket_channel.dart';

final _key = RegExp(r'^[0-9a-f]{64}$');

/// The same places as in internal/localkey: the file that MEMO_LOCAL_TOKEN_FILE
/// names, else the one beside the address of the person's Memo.
String readLocalKey({Map<String, String>? environment}) {
  final env = environment ?? Platform.environment;
  var file = env['MEMO_LOCAL_TOKEN_FILE'] ?? '';
  final session = env['XDG_RUNTIME_DIR'] ?? '';
  if (file.isEmpty && session.isNotEmpty) file = p.join(session, 'memo', 'token');
  if (file.isEmpty) return '';
  try {
    final key = File(file).readAsStringSync().trim();
    return _key.hasMatch(key) ? key : '';
  } on FileSystemException {
    return '';
  }
}

WebSocketChannel connectWebSocket(Uri uri, Map<String, String> headers) =>
    IOWebSocketChannel.connect(uri, headers: headers);
