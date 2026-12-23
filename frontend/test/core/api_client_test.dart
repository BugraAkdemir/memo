import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/friendly_error.dart';

/// A fake [HttpClientAdapter] that answers GET /api/chats with a fixed body.
/// Real sockets aren't usable under `flutter test` (see
/// settings_toggle_race_test.dart for why), so this hooks Dio's adapter
/// layer directly instead.
class _FakeChatsAdapter implements HttpClientAdapter {
  final dynamic body;
  _FakeChatsAdapter(this.body);

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    return ResponseBody.fromString(
      jsonEncode(body),
      200,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

/// Answers every request with an error the backend has put into words.
class _WordedErrorAdapter implements HttpClientAdapter {
  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async => ResponseBody.fromString(
    'Bu model için yeterli boş bellek yok.\n',
    500,
    headers: {
      Headers.contentTypeHeader: ['text/plain; charset=utf-8'],
      wordedErrorHeader: ['out_of_memory'],
    },
  );

  @override
  void close({bool force = false}) {}
}

// Regression test for BUG-L2: listChats()'s object-wrapped fallback branch
// did `res.data['chats'] as List` guarded only by a `!= null` check, so a
// malformed 'chats' field (backend bug, proxy mangling the body, etc.) threw
// a raw, unhelpful TypeError instead of the descriptive Exception the
// sibling root-list branch already produces via `_guard<List>`.
void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  test('a failed model start and a failed transcription keep the backend\'s sentence', () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = _WordedErrorAdapter();
    final worded = isA<WordedException>()
        .having((e) => e.message, 'message', 'Bu model için yeterli boş bellek yok.')
        .having((e) => e.code, 'code', 'out_of_memory');
    await expectLater(client.startModel(path: '/m.gguf'), throwsA(worded));
    await expectLater(client.transcribeAudio(Uint8List(4)), throwsA(worded));
  });

  test('uninstallMemo() says where the memory was kept, and null when there was none', () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = _FakeChatsAdapter({'status': 'ok', 'memory_backup': '/home/a/memo-memory-backup-1'});
    expect(await client.uninstallMemo(keepMemory: true), '/home/a/memo-memory-backup-1');
    client.dio.httpClientAdapter = _FakeChatsAdapter({'status': 'ok', 'memory_backup': ''});
    expect(await client.uninstallMemo(keepMemory: false), isNull);
  });

  test('listChats() parses the object-wrapped {"chats": [...]} shape', () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = _FakeChatsAdapter({
      'chats': [
        {
          'id': 'a',
          'title': 'Sohbet A',
          'created_at': '',
          'updated_at': '',
          'msg_count': 0,
        },
      ],
    });

    final chats = await client.listChats();

    expect(chats, hasLength(1));
    expect(chats.first.id, 'a');
  });

  test('listChats() throws a descriptive Exception when "chats" is malformed', () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = _FakeChatsAdapter({'chats': 'not a list'});

    expect(
      () => client.listChats(),
      throwsA(
        isA<Exception>().having(
          (e) => e.toString(),
          'message',
          contains('Expected List'),
        ),
      ),
    );
  });

  // Regression tests for BUG-L5: a desktop client restarted with ngrok
  // auto-start on used to send its very first request with no
  // X-Memo-Token at all, because the token was only ever learned
  // in-memory from a getRemoteAccess()/setRemoteAccess() response —
  // reset to nothing on every app launch, while the backend could already
  // be bound to 0.0.0.0 (token-gated) before any such call happened.
  // DT6-2: on web dio aborts a request that has no response headers after
  // connectTimeout, so a slow IMAP call (Gmail 3-6 s) became "Internet
  // connection issue" at a 5 s connect timeout. Native keeps the real TCP
  // connect timeout.
  group('connect timeout (DT6-2)', () {
    test('web waits as long as a normal request, native fails fast', () {
      expect(
        MemoApiClient.connectTimeoutFor(web: true),
        const Duration(seconds: 120),
      );
      expect(
        MemoApiClient.connectTimeoutFor(web: false),
        const Duration(seconds: 5),
      );
    });

    test('the client uses it', () {
      final api = MemoApiClient(baseUrl: 'http://memo.test');
      expect(api.dio.options.connectTimeout, MemoApiClient.connectTimeoutFor());
      expect(
        MemoApiClient.connectTimeoutFor(web: true),
        api.dio.options.receiveTimeout,
      );
    });
  });

  group('remote-access token persistence (BUG-L5)', () {
    test('savedRemoteToken seeds the X-Memo-Token header before any request', () {
      final client = MemoApiClient(
        baseUrl: 'http://memo.test',
        savedRemoteToken: 'cached-from-last-launch',
      );

      expect(
        client.dio.options.headers['X-Memo-Token'],
        'cached-from-last-launch',
      );
    });

    test('an empty or null savedRemoteToken does not set the header', () {
      final withNull = MemoApiClient(baseUrl: 'http://memo.test');
      final withEmpty = MemoApiClient(
        baseUrl: 'http://memo.test',
        savedRemoteToken: '',
      );

      expect(withNull.dio.options.headers.containsKey('X-Memo-Token'), isFalse);
      expect(withEmpty.dio.options.headers.containsKey('X-Memo-Token'), isFalse);
    });

    test('getRemoteAccess() applies and persists a freshly learned token', () async {
      String? persisted;
      final client = MemoApiClient(
        baseUrl: 'http://memo.test',
        onRemoteTokenLearned: (token) => persisted = token,
      );
      client.dio.httpClientAdapter = _FakeChatsAdapter({
        'enabled': true,
        'token': 'freshly-issued-token',
      });

      await client.getRemoteAccess();

      expect(client.dio.options.headers['X-Memo-Token'], 'freshly-issued-token');
      expect(persisted, 'freshly-issued-token');
    });

    test('getRemoteAccess() with no token in the response does not clobber the header or fire the callback', () async {
      var callbackFired = false;
      final client = MemoApiClient(
        baseUrl: 'http://memo.test',
        savedRemoteToken: 'still-the-cached-one',
        onRemoteTokenLearned: (_) => callbackFired = true,
      );
      client.dio.httpClientAdapter = _FakeChatsAdapter({'enabled': false});

      await client.getRemoteAccess();

      expect(client.dio.options.headers['X-Memo-Token'], 'still-the-cached-one');
      expect(callbackFired, isFalse);
    });
  });

  group('syncRoutineUtcOffset (BUG_REPORT TD-1)', () {
    test('posts the current UTC offset to the sync-offset endpoint', () async {
      final client = MemoApiClient(baseUrl: 'http://memo.test');
      final adapter = _CapturingAdapter({'changed': 0});
      client.dio.httpClientAdapter = adapter;

      await client.syncRoutineUtcOffset();

      expect(adapter.lastPath, '/api/routines/sync-offset');
      expect(
        adapter.lastData,
        containsPair(
          'utc_offset_minutes',
          DateTime.now().timeZoneOffset.inMinutes,
        ),
      );
    });

    test('swallows a failed request instead of throwing', () async {
      final client = MemoApiClient(baseUrl: 'http://memo.test');
      client.dio.httpClientAdapter = _ThrowingAdapter();

      // Must not throw — this is a best-effort background call fired
      // unawaited from connectionStatusProvider; a network error here must
      // never surface as an unhandled exception.
      await client.syncRoutineUtcOffset();
    });
  });

  // Regression tests for PLAN_chatid_refactor.md Faz 4: sendMessageStream
  // used to send only {"message"}, so the backend always wrote into
  // whichever chat it considered globally "active" — a hazard once a second
  // long-lived client (internal/replcli's terminal REPL) can switch/create
  // chats on the same backend at any time. chatId must now be forwarded as
  // chat_id when the caller has one.
  group('sendMessageStream chat_id (PLAN_chatid_refactor.md Faz 4)', () {
    test('includes chat_id in the request body when provided', () async {
      final client = MemoApiClient(baseUrl: 'http://memo.test');
      final adapter = _CapturingStreamAdapter('data: {"done":true}\n\n');
      client.dio.httpClientAdapter = adapter;

      await client.sendMessageStream('hello', chatId: 'chat-A').toList();

      expect(adapter.lastPath, '/api/send/stream');
      expect(adapter.lastData, containsPair('message', 'hello'));
      expect(adapter.lastData, containsPair('chat_id', 'chat-A'));
    });

    test('omits chat_id from the request body when not provided', () async {
      final client = MemoApiClient(baseUrl: 'http://memo.test');
      final adapter = _CapturingStreamAdapter('data: {"done":true}\n\n');
      client.dio.httpClientAdapter = adapter;

      await client.sendMessageStream('hello').toList();

      expect(adapter.lastData, containsPair('message', 'hello'));
      expect(adapter.lastData!.containsKey('chat_id'), isFalse);
    });

    test('omits chat_id when it is an empty string', () async {
      final client = MemoApiClient(baseUrl: 'http://memo.test');
      final adapter = _CapturingStreamAdapter('data: {"done":true}\n\n');
      client.dio.httpClientAdapter = adapter;

      await client.sendMessageStream('hello', chatId: '').toList();

      expect(adapter.lastData!.containsKey('chat_id'), isFalse);
    });
  });

  // Faz 1.4, docs/plans/PLAN_voice_live_mode_faz1.md: synthesizeSpeech is
  // handleTTSSynthesize's client-side counterpart -- unlike most endpoints
  // here it must round-trip raw, non-JSON bytes (Content-Type: audio/wav),
  // not a decoded JSON body.
  group('synthesizeSpeech (Faz 1.4)', () {
    test('posts {"text": ...} and returns the raw WAV bytes unchanged', () async {
      final client = MemoApiClient(baseUrl: 'http://memo.test');
      final wantBytes = Uint8List.fromList([82, 73, 70, 70, 1, 2, 3, 4]); // "RIFF" + fake data
      final adapter = _CapturingBytesAdapter(wantBytes);
      client.dio.httpClientAdapter = adapter;

      final gotBytes = await client.synthesizeSpeech('merhaba');

      expect(adapter.lastPath, '/api/tts/synthesize');
      expect(adapter.lastData, containsPair('text', 'merhaba'));
      expect(gotBytes, equals(wantBytes));
    });

    test('propagates a synthesis failure instead of swallowing it', () async {
      final client = MemoApiClient(baseUrl: 'http://memo.test');
      client.dio.httpClientAdapter = _ThrowingAdapter();

      // Unlike syncRoutineUtcOffset's best-effort fire-and-forget, a voice
      // test button (_LiveModeVoiceTest) needs the real error to show the
      // user why nothing played -- this must not be silently swallowed.
      expect(
        () => client.synthesizeSpeech('merhaba'),
        throwsA(isA<DioException>()),
      );
    });
  });

  group('auth endpoints', () {
  test('fetchSetupStatus parses needs_setup and auth_mode', () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = _FakeAuthAdapter({
      '/api/setup/status': (200, {'needs_setup': true, 'auth_mode': 'password'}),
    });
    final ss = await client.fetchSetupStatus();
    expect(ss.needsSetup, isTrue);
    expect(ss.authMode, 'password');
  });

  test('probeAuth distinguishes ok / unauthorized / down', () async {
    final ok = MemoApiClient(baseUrl: 'http://memo.test');
    ok.dio.httpClientAdapter = _FakeAuthAdapter({'/api/version': (200, {})});
    expect(await ok.probeAuth(), ApiAuthStatus.ok);

    final unauthorized = MemoApiClient(baseUrl: 'http://memo.test');
    unauthorized.dio.httpClientAdapter = _FakeAuthAdapter({'/api/version': (401, {})});
    expect(await unauthorized.probeAuth(), ApiAuthStatus.unauthorized);

    final down = MemoApiClient(baseUrl: 'http://memo.test');
    down.dio.httpClientAdapter = _FakeAuthAdapter({});
    expect(await down.probeAuth(), ApiAuthStatus.down);
  });

  test('setSessionToken sets header and fires onRemoteTokenLearned', () async {
    String? learned;
    final client = MemoApiClient(
      baseUrl: 'http://memo.test',
      onRemoteTokenLearned: (t) => learned = t,
    );
    client.setSessionToken('sess-tok');
    expect(client.dio.options.headers['X-Memo-Token'], 'sess-tok');
    expect(learned, 'sess-tok');
  });

  test('setupCreateAdmin returns the session token', () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = _FakeAuthAdapter({
      '/api/setup/create-admin': (200, {'session_token': 'boot-tok', 'role': 'admin'}),
    });
    expect(await client.setupCreateAdmin('admin', 'pw'), 'boot-tok');
  });

  test('login parses session_token and role; loginRemote delegates', () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = _FakeAuthAdapter({
      '/api/auth/login': (200, {'session_token': 's-tok', 'role': 'user'}),
    });
    final res = await client.login('kaya', 'pw');
    expect(res.sessionToken, 's-tok');
    expect(res.role, 'user');
    expect(await client.loginRemote('kaya', 'pw'), 's-tok');
  });

  test('changeAccountPassword sends current_password and new_password', () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    Map<String, dynamic>? sentBody;
    client.dio.httpClientAdapter = _FakeAuthAdapter(
      {
        '/api/accounts/a1/password': (200, {'ok': true}),
      },
      onRequest: (options) {
          if (options.path == '/api/accounts/a1/password') {
            sentBody = Map<String, dynamic>.from(options.data as Map);
          }
      },
    );
    await client.changeAccountPassword('a1', currentPassword: 'old', newPassword: 'new');
    expect(sentBody, {'current_password': 'old', 'new_password': 'new'});
  });

  test('listAccounts/createAccount/deleteAccount map to the accounts routes', () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    final paths = <String>[];
      client.dio.httpClientAdapter = _FakeAuthAdapter(
        {
          '/api/accounts': (200, [
            {'id': 'a1', 'username': 'admin', 'role': 'admin'},
          ]),
        },
        onRequest: (options) => paths.add(options.path),
      );
      final accounts = await client.listAccounts();
      expect(accounts, hasLength(1));
      expect(accounts.first['username'], 'admin');
      // POST /api/accounts and DELETE /api/accounts/a1 — same map keys
      // (path-based), but the stub above only answers GET /api/accounts.
      client.dio.httpClientAdapter = _FakeAuthAdapter(
        {
          '/api/accounts': (200, {'ok': true}),
          '/api/accounts/a1': (200, {'ok': true}),
        },
        onRequest: (options) => paths.add(options.path),
      );
      await client.createAccount('kaya', 'pw', 'user');
      await client.deleteAccount('a1');
    expect(paths, containsAll(['/api/accounts', '/api/accounts', '/api/accounts/a1']));
  });

  // ─── Faz 5.1.1 (yapacam.md): granular per-account permissions ───

  test('login parses permissions alongside session_token and role', () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = _FakeAuthAdapter({
      '/api/auth/login': (200, {
        'session_token': 's-tok',
        'role': 'user',
        'permissions': {'models': true, 'memory': false, 'agent': true},
      }),
    });
    final res = await client.login('kaya', 'pw');
    expect(res.permissions.models, isTrue);
    expect(res.permissions.memory, isFalse);
    expect(res.permissions.agent, isTrue);
    // Fields absent from the response body default to false, not a crash.
    expect(res.permissions.calendar, isFalse);
  });

  test('login with no permissions key in the response defaults to all-false',
      () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = _FakeAuthAdapter({
      '/api/auth/login': (200, {'session_token': 's-tok', 'role': 'admin'}),
    });
    final res = await client.login('admin', 'pw');
    expect(res.permissions.models, isFalse);
    expect(res.permissions.memory, isFalse);
  });

  test('createAccount sends the permissions object in the request body',
      () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    Map<String, dynamic>? sentBody;
    client.dio.httpClientAdapter = _FakeAuthAdapter(
      {'/api/accounts': (200, {'ok': true})},
      onRequest: (options) => sentBody = Map<String, dynamic>.from(options.data as Map),
    );
    await client.createAccount(
      'dave',
      'pw',
      'user',
      permissions: const AccountPermissions(models: true, routines: true),
    );
    expect(sentBody?['username'], 'dave');
    expect(sentBody?['role'], 'user');
    expect(sentBody?['permissions'], {
      'models': true,
      'memory': false,
      'agent': false,
      'calendar': false,
      'whatsapp': false,
      'telegram': false,
      'routines': true,
    });
  });

  test('createAccount with no permissions argument sends an all-false object',
      () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    Map<String, dynamic>? sentBody;
    client.dio.httpClientAdapter = _FakeAuthAdapter(
      {'/api/accounts': (200, {'ok': true})},
      onRequest: (options) => sentBody = Map<String, dynamic>.from(options.data as Map),
    );
    await client.createAccount('eve', 'pw', 'admin');
    expect(sentBody?['permissions'], {
      'models': false,
      'memory': false,
      'agent': false,
      'calendar': false,
      'whatsapp': false,
      'telegram': false,
      'routines': false,
    });
  });

  test('updateAccountPermissions PUTs the permissions object to the right path',
      () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    Map<String, dynamic>? sentBody;
    String? sentPath;
    client.dio.httpClientAdapter = _FakeAuthAdapter(
      {'/api/accounts/a1/permissions': (200, {'ok': true})},
      onRequest: (options) {
        sentPath = options.path;
        sentBody = Map<String, dynamic>.from(options.data as Map);
      },
    );
    await client.updateAccountPermissions(
      'a1',
      const AccountPermissions(memory: true),
    );
    expect(sentPath, '/api/accounts/a1/permissions');
    expect(sentBody?['memory'], true);
    expect(sentBody?['models'], false);
  });

  test('fetchKiloModels posts to /api/kilo/models with no body required',
      () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    String? sentPath;
    client.dio.httpClientAdapter = _FakeAuthAdapter(
      {
        '/api/kilo/models': (200, {
          'status': 'ok',
          'models': [
            {'id': 'kilo-auto/free', 'name': 'Auto Free', 'is_free': true},
          ],
        }),
      },
      onRequest: (options) => sentPath = options.path,
    );
    final result = await client.fetchKiloModels();
    expect(sentPath, '/api/kilo/models');
    expect(result['status'], 'ok');
    expect((result['models'] as List).first['id'], 'kilo-auto/free');
  });

  test(
      'fetchOpenCodeZenModels posts to /api/opencode-zen/models with no body required',
      () async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    String? sentPath;
    client.dio.httpClientAdapter = _FakeAuthAdapter(
      {
        '/api/opencode-zen/models': (200, {
          'status': 'ok',
          'models': [
            {'id': 'deepseek-v4-flash-free', 'name': 'deepseek-v4-flash-free', 'is_free': true},
          ],
        }),
      },
      onRequest: (options) => sentPath = options.path,
    );
    final result = await client.fetchOpenCodeZenModels();
    expect(sentPath, '/api/opencode-zen/models');
    expect(result['status'], 'ok');
    expect((result['models'] as List).first['id'], 'deepseek-v4-flash-free');
  });
  });

  group('isAlive', () {
    test('a 401 response counts as alive — the backend is up, just needs credentials', () async {
      final client = MemoApiClient(baseUrl: 'http://memo.test');
      client.dio.httpClientAdapter = _FakeAuthAdapter({
        '/api/version': (401, {'error': 'unauthorized: missing or invalid credential'}),
      });
      expect(await client.isAlive(), isTrue);
    });

    test('a transport-level failure counts as not alive', () async {
      final client = MemoApiClient(baseUrl: 'http://memo.test');
      client.dio.httpClientAdapter = _ThrowingAdapter();
      expect(await client.isAlive(), isFalse);
    });

    test('a 200 response counts as alive', () async {
      final client = MemoApiClient(baseUrl: 'http://memo.test');
      client.dio.httpClientAdapter = _FakeAuthAdapter({
        '/api/version': (200, {'version': 'v1'}),
      });
      expect(await client.isAlive(), isTrue);
    });
  });
}

/// A fake [HttpClientAdapter] that records the last request's path and JSON
/// body like [_CapturingAdapter], but answers with raw bytes and an
/// audio/wav content type instead of encoding [body] as JSON -- for
/// endpoints like /api/tts/synthesize that reply with binary data directly.
class _CapturingBytesAdapter implements HttpClientAdapter {
  final Uint8List bytes;
  String? lastPath;
  Map<String, dynamic>? lastData;
  _CapturingBytesAdapter(this.bytes);

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    lastPath = options.path;
    if (options.data is Map) {
      lastData = Map<String, dynamic>.from(options.data as Map);
    }
    return ResponseBody.fromBytes(
      bytes,
      200,
      headers: {
        Headers.contentTypeHeader: ['audio/wav'],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

/// A fake [HttpClientAdapter] that records the last request's path and JSON
/// body, and answers with [body].
class _CapturingAdapter implements HttpClientAdapter {
  final dynamic body;
  String? lastPath;
  Map<String, dynamic>? lastData;
  _CapturingAdapter(this.body);

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    lastPath = options.path;
    if (options.data is Map) {
      lastData = Map<String, dynamic>.from(options.data as Map);
    }
    return ResponseBody.fromString(
      jsonEncode(body),
      200,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

/// A fake [HttpClientAdapter] for `responseType: ResponseType.stream`
/// endpoints (SSE) — records the last request's path and JSON body like
/// [_CapturingAdapter], but answers with [sseBody] as a byte stream instead
/// of a single decoded JSON response.
class _CapturingStreamAdapter implements HttpClientAdapter {
  final String sseBody;
  String? lastPath;
  Map<String, dynamic>? lastData;
  _CapturingStreamAdapter(this.sseBody);

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    lastPath = options.path;
    if (options.data is Map) {
      lastData = Map<String, dynamic>.from(options.data as Map);
    }
    return ResponseBody.fromBytes(
      utf8.encode(sseBody),
      200,
      headers: {
        Headers.contentTypeHeader: ['text/event-stream'],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

/// A fake [HttpClientAdapter] that always fails the request, standing in for
/// an unreachable backend.
class _ThrowingAdapter implements HttpClientAdapter {
  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    throw DioException(
      requestOptions: options,
      error: 'connection refused',
    );
  }

  @override
  void close({bool force = false}) {}
}

/// Answers per-path with a fixed (status, body) pair and records every
/// request — mirrors _FakeChatsAdapter but lets a single stub cover the
/// setup/login/accounts routes for the auth client tests.
class _FakeAuthAdapter implements HttpClientAdapter {
  _FakeAuthAdapter(this.responses, {this.onRequest});
  final Map<String, (int, Object?)> responses;
  final void Function(RequestOptions options)? onRequest;

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    onRequest?.call(options);
    final (status, body) = responses[options.path] ?? (500, {'error': 'no stub for ${options.path}'});
    return ResponseBody.fromString(
      jsonEncode(body),
      status,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

