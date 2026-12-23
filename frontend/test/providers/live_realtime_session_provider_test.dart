import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/live_realtime_session_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';

/// Chat c1 is open; records what is saved into which chat.
class _Backend implements HttpClientAdapter {
  _Backend({this.incognito = false});
  final bool incognito;
  final saved = <Map<Object?, Object?>>[];

  @override
  Future<ResponseBody> fetch(RequestOptions o, Stream<Uint8List>? r, Future<void>? c) async {
    if (o.path == '/api/messages/append') saved.add(o.data as Map);
    final body = switch (o.path) {
      '/api/chats/active' => {'id': 'c1'},
      '/api/incognito' => {'enabled': incognito},
      '/api/messages' => <Object>[],
      _ => {'ok': 'true'},
    };
    return ResponseBody.fromString(jsonEncode(body), 200,
        headers: {Headers.contentTypeHeader: [Headers.jsonContentType]});
  }

  @override
  void close({bool force = false}) {}
}

Future<ProviderContainer> _container(_Backend backend) async {
  SharedPreferences.setMockInitialValues({});
  final prefs = await SharedPreferences.getInstance();
  final client = MemoApiClient(baseUrl: 'http://memo.test');
  client.dio.httpClientAdapter = backend;
  final container = ProviderContainer(overrides: [
    apiClientProvider.overrideWithValue(client),
    prefsProvider.overrideWithValue(prefs),
    authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
  ]);
  addTearDown(container.dispose);
  await container.read(authGateProvider.future);
  container.listen(messagesProvider, (_, _) {});
  await container.read(messagesProvider.future);
  container.read(incognitoProvider);
  await Future<void>.delayed(const Duration(milliseconds: 50));
  return container;
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  group('live conversation transcript', () {
    test('stays in the chat it was started in', () async {
      final backend = _Backend();
      final container = await _container(backend);
      final live = container.read(liveRealtimeSessionProvider.notifier)..beginTranscript();
      live.recordLine('user', 'first');
      expect(container.read(messagesProvider).valueOrNull!.single.content, 'first');

      await container.read(activeChatIdProvider.notifier).switchTo('c2');
      await container.read(messagesProvider.future);
      live.recordLine('assistant', 'second');
      await Future<void>.delayed(const Duration(milliseconds: 50));
      expect(backend.saved.map((m) => m['chat_id']), ['c1', 'c1']);
      expect(container.read(messagesProvider).valueOrNull, isEmpty,
          reason: 'the line belongs to the other chat');
    });

    test('is not saved when it was started in Incognito', () async {
      final backend = _Backend(incognito: true);
      final container = await _container(backend);
      container.read(liveRealtimeSessionProvider.notifier)
        ..beginTranscript()
        ..recordLine('user', 'secret');
      await Future<void>.delayed(const Duration(milliseconds: 50));
      expect(backend.saved, isEmpty);
      expect(container.read(messagesProvider).valueOrNull!.single.content, 'secret');
    });
  });

  group('live conversation and Incognito', () {
    test('does not start while Incognito is on, and says why', () async {
      final container = await _container(_Backend(incognito: true));
      final live = container.read(liveRealtimeSessionProvider.notifier);
      final connecting = live.connect('google_live');
      expect(container.read(liveRealtimeSessionProvider).status, LiveRealtimeSessionStatus.error,
          reason: 'nothing was opened, not even for a moment');
      await connecting;
      expect(container.read(errorMessageProvider), L10n.t('live_realtime_incognito'));
    });

    test('ends when Incognito is switched on, and says why', () async {
      final container = await _container(_Backend());
      final live = container.read(liveRealtimeSessionProvider.notifier);
      final connecting = live.connect('google_live');
      expect(live.isActive, isTrue);

      await container.read(incognitoProvider.notifier).toggle();
      await connecting;
      expect(container.read(liveRealtimeSessionProvider).status, LiveRealtimeSessionStatus.idle);
      expect(container.read(errorMessageProvider), L10n.t('live_realtime_incognito'));
    });

    test('switching Incognito on without a conversation says nothing', () async {
      final container = await _container(_Backend());
      container.read(liveRealtimeSessionProvider);
      await container.read(incognitoProvider.notifier).toggle();
      expect(container.read(incognitoProvider), isTrue);
      expect(container.read(errorMessageProvider), isEmpty);
    });
  });

  group('buildLiveModeSessionWsUrl', () {
    test('http -> ws, same host/port', () {
      expect(
        buildLiveModeSessionWsUrl('http://127.0.0.1:8090'),
        'ws://127.0.0.1:8090/api/livemode/session',
      );
    });

    test('https -> wss', () {
      expect(
        buildLiveModeSessionWsUrl('https://memo.example.com:8443'),
        'wss://memo.example.com:8443/api/livemode/session',
      );
    });

    test('replaces any existing path with the session path', () {
      expect(
        buildLiveModeSessionWsUrl('http://127.0.0.1:8090/some/other/path'),
        'ws://127.0.0.1:8090/api/livemode/session',
      );
    });
  });

  group('LiveRealtimeSessionState', () {
    test('defaults to idle with no error', () {
      const state = LiveRealtimeSessionState();
      expect(state.status, LiveRealtimeSessionStatus.idle);
      expect(state.error, isNull);
    });
  });

  group('LiveModeSessionControlFrame.fromJson', () {
    test('parses a transcript frame', () {
      final frame = LiveModeSessionControlFrame.fromJson({
        'type': 'transcript',
        'transcript': 'kapıyı kilitle',
      });
      expect(frame.type, 'transcript');
      expect(frame.transcript, 'kapıyı kilitle');
      expect(frame.error, isNull);
    });

    test('parses an error frame', () {
      final frame = LiveModeSessionControlFrame.fromJson({
        'type': 'error',
        'error': 'connection reset',
      });
      expect(frame.type, 'error');
      expect(frame.error, 'connection reset');
    });

    test('defaults type to empty string when missing', () {
      final frame = LiveModeSessionControlFrame.fromJson({});
      expect(frame.type, '');
      expect(frame.transcript, isNull);
      expect(frame.error, isNull);
    });

    test('parses a bare interrupted frame (barge-in)', () {
      final frame = LiveModeSessionControlFrame.fromJson({'type': 'interrupted'});
      expect(frame.type, 'interrupted');
      expect(frame.transcript, isNull);
      expect(frame.error, isNull);
    });
  });
}
