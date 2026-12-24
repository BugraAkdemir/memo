import 'dart:convert';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/local_key.dart';
import 'package:memo_flutter/core/local_key_io.dart' as here;

/// A Memo that answers only who shows its key, like internal/webserver/local_key.go.
class _Memo {
  _Memo(this._server);

  final HttpServer _server;
  String key = _keyOf('a');
  final asked = <String>[];

  static Future<_Memo> start() async {
    final memo = _Memo(await HttpServer.bind(InternetAddress.loopbackIPv4, 0));
    memo._server.listen(memo._answer);
    return memo;
  }

  String get url => 'http://127.0.0.1:${_server.port}';
  Future<void> stop() => _server.close(force: true);

  Future<void> _answer(HttpRequest r) async {
    final shown = r.headers.value('authorization');
    asked.add('${r.method} ${r.uri.path} $shown');
    if (shown != 'Bearer $key') {
      r.response.statusCode = 401;
      return r.response.close();
    }
    if (WebSocketTransformer.isUpgradeRequest(r)) {
      final socket = await WebSocketTransformer.upgrade(r);
      socket.add('hello');
      return socket.close();
    }
    if (r.uri.path.startsWith('/api/files/outbox/')) {
      // As Go writes it; Dart's server takes only ASCII in a header.
      final socket = await r.response.detachSocket(writeHeaders: false);
      socket.add(utf8.encode('HTTP/1.1 200 OK\r\ncontent-length: 3\r\n'
          r'content-disposition: attachment; filename="Ağustos \"son\".pdf"' '\r\n\r\n'));
      socket.add([1, 2, 3]);
      return socket.close();
    }
    final body = await utf8.decoder.bind(r).join();
    r.response.headers.contentType = ContentType.json;
    r.response.write(jsonEncode({'got': body}));
    return r.response.close();
  }
}

String _keyOf(String digit) => digit * 64;

void main() {
  late _Memo memo;
  var inFile = '';
  final noNetwork = HttpOverrides.current; // what the test binding puts in place

  setUp(() async {
    HttpOverrides.global = null;
    memo = await _Memo.start();
    inFile = memo.key;
    debugReadLocalKey = () => inFile;
  });
  tearDown(() async {
    debugReadLocalKey = null;
    HttpOverrides.global = noNetwork;
    await memo.stop();
  });

  test('every request of the window shows the key', () async {
    final api = MemoApiClient(baseUrl: memo.url);
    await api.dio.get('/api/status');
    final res = await api.dio.post('/api/chats/new', data: {'activate': false});
    expect(res.data['got'], '{"activate":false}');
    final stream = await api.dio.get<ResponseBody>('/api/events',
        options: Options(responseType: ResponseType.stream));
    expect(await utf8.decoder.bind(stream.data!.stream).join(), contains('got'));
    expect(memo.asked, hasLength(3));
    expect(memo.asked, everyElement(endsWith('Bearer ${memo.key}')));
  });

  test('Memo started anew: the new key is read, once', () async {
    final api = MemoApiClient(baseUrl: memo.url);
    await api.dio.get('/api/status');
    memo.key = _keyOf('b');
    // The file is written before Memo answers, but after this request read it.
    var reads = 0;
    debugReadLocalKey = () => ++reads == 1 ? _keyOf('a') : memo.key;
    final res = await api.dio.post('/api/chats/new', data: {'n': 1});
    expect(res.data['got'], '{"n":1}');
    expect(memo.asked, hasLength(3));
  });

  test('a refusal that stays is an error, not a loop', () async {
    final api = MemoApiClient(baseUrl: memo.url);
    var reads = 0;
    debugReadLocalKey = () => _keyOf('${++reads % 10}');
    await expectLater(
        api.dio.get('/api/status'),
        throwsA(isA<DioException>()
            .having((e) => e.response?.statusCode, 'status', 401)));
    expect(memo.asked, hasLength(2));
  });

  test('a file that Memo hands over in a chat is fetched with the key', () async {
    final (name, bytes) = await MemoApiClient(baseUrl: memo.url).downloadSharedFile('/api/files/outbox/abc');
    expect(name, 'Ağustos "son".pdf');
    expect(bytes, [1, 2, 3]);
    expect(memo.asked, ['GET /api/files/outbox/abc Bearer ${memo.key}']);
    expect(sharedFileName('attachment; filename="rapor.pdf"'), 'rapor.pdf');
    expect(sharedFileName('inline'), '');
  });

  test('the live conversation shows the key too', () async {
    final channel = connectWithLocalKey(
        Uri.parse('${memo.url.replaceFirst('http', 'ws')}/api/livemode/session'));
    await channel.ready;
    expect(await channel.stream.first, 'hello');
  });

  test('the key is for this computer only', () {
    expect(localKeyHeaders('http://127.0.0.1:8090/api/status'),
        {'Authorization': 'Bearer $inFile'});
    expect(localKeyHeaders('ws://localhost:8090/api/livemode/session'), isNotEmpty);
    for (final other in ['http://192.168.1.5:8090', 'https://memo.example.ts.net', 'http://127.0.0.1.example.org']) {
      expect(localKeyHeaders(other), isEmpty, reason: other);
    }
    inFile = '';
    expect(localKeyHeaders('http://127.0.0.1:8090'), isEmpty);
    // A client of another computer has no part of this, not even a delay.
    expect(MemoApiClient(baseUrl: 'http://192.168.1.5:8090').dio.interceptors.length,
        Dio().interceptors.length);
  });

  test('the file with the key', () {
    final dir = Directory.systemTemp.createTempSync('memo-key');
    addTearDown(() => dir.deleteSync(recursive: true));
    final file = File('${dir.path}/memo/token')..createSync(recursive: true);
    final session = {'XDG_RUNTIME_DIR': dir.path};
    file.writeAsStringSync(_keyOf('c'));
    expect(here.readLocalKey(environment: session), _keyOf('c'));
    expect(here.readLocalKey(environment: {'MEMO_LOCAL_TOKEN_FILE': file.path}), _keyOf('c'));
    expect(here.readLocalKey(environment: {'MEMO_LOCAL_TOKEN_FILE': '${dir.path}/none', ...session}), '');
    expect(here.readLocalKey(environment: {}), '');
    for (final odd in ['', 'short', '${_keyOf('c')}0', 'x' * 64, '${_keyOf('c')}\r\nX: y']) {
      file.writeAsStringSync(odd);
      expect(here.readLocalKey(environment: session), '', reason: odd);
    }
  });
}
