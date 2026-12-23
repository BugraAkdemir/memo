import 'dart:async';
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
import 'package:memo_flutter/providers/settings_provider.dart';

const _user = {'role': 'user', 'content': 'q', 'timestamp': '10:00'};
const _answer = {'role': 'assistant', 'content': 'a', 'timestamp': '10:01'};
const _user2 = {'role': 'user', 'content': 'q2', 'timestamp': '10:02'};
const _answer2 = {'role': 'assistant', 'content': 'a2', 'timestamp': '10:03'};

class _Backend implements HttpClientAdapter {
  List<Map<String, dynamic>> saved = [];
  bool incognito = false;
  bool away = false;

  /// What a send answers with, as SSE.
  List<Map<String, Object?>> reply = const [];
  final seen = <RequestOptions>[];

  Iterable<RequestOptions> calls(String path) => seen.where((o) => o.path == path);

  @override
  Future<ResponseBody> fetch(RequestOptions o, Stream<Uint8List>? r, Future<void>? c) async {
    seen.add(o);
    if (away) {
      throw DioException.connectionError(requestOptions: o, reason: 'refused');
    }
    ResponseBody json(Object body) => ResponseBody.fromString(jsonEncode(body), 200,
        headers: {Headers.contentTypeHeader: [Headers.jsonContentType]});
    switch (o.path) {
      case '/api/chats/active':
        return json({'id': 'c1'});
      case '/api/chats/cli-provider':
        return json({'cli_provider': ''});
      case '/api/chats/turn':
        return json({'running': false});
      case '/api/incognito':
        return json({'enabled': incognito});
      case '/api/messages':
        return json(saved);
      case '/api/messages/delete':
      case '/api/messages/update':
        return json({'ok': 'true'});
      case '/api/memory/explicit/save':
        return json({'ok': true});
      case '/api/send/stream':
      case '/api/send_file/stream':
        return ResponseBody.fromString(
            [for (final chunk in reply) 'data: ${jsonEncode(chunk)}\n\n'].join(), 200);
    }
    return ResponseBody.fromString('not found', 404);
  }

  @override
  void close({bool force = false}) {}
}

Future<ProviderContainer> _open(_Backend backend) async {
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
  container.listen(authGateProvider, (_, _) {}); // it forgets its answer when nobody listens
  await container.read(authGateProvider.future);
  await container.read(activeChatIdProvider.future);
  container.listen(messagesProvider, (_, _) {}); // the chat screen watches it
  await container.read(messagesProvider.future);
  return container;
}

List<String> _shown(ProviderContainer c) =>
    [for (final m in c.read(messagesProvider).valueOrNull ?? const []) m.content];

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  // The bubbles of /remember exist only on this screen, so positions on the
  // screen and in the server's chat differ: deleting one of them deleted the
  // next real question instead.
  test('edit and delete after /remember reach the message that was meant', () async {
    final backend = _Backend()..saved = [_user, _answer];
    final container = await _open(backend);
    final notifier = container.read(messagesProvider.notifier);
    expect(await notifier.sendMessage('/remember my cat is Tekir'), isTrue);

    backend.saved = [_user, _answer, _user2, _answer2];
    await notifier.refresh();
    final shown = _shown(container);
    expect(shown.length, 6);
    expect(shown[2], '/remember my cat is Tekir', reason: 'it stays where it was said');
    expect(shown.sublist(4), ['q2', 'a2']);
    expect(shown[3], L10n.t('memory_remembered', {'text': 'my cat is Tekir'}));
    expect(shown[3], contains('my cat is Tekir'));

    await notifier.deleteMessage(3); // Memo's reply to /remember
    expect(backend.calls('/api/messages/delete'), isEmpty);
    expect(_shown(container).length, 5);

    await notifier.deleteMessage(3); // q2, the third message on the server
    expect((backend.calls('/api/messages/delete').single.data as Map)['index'], 2);

    await notifier.updateMessage(1, 'a, corrected');
    expect((backend.calls('/api/messages/update').single.data as Map)['index'], 1);
    expect(_shown(container)[1], 'a, corrected');
  });

  test('/remember saves nothing in Incognito and says so', () async {
    final backend = _Backend()..incognito = true;
    final container = await _open(backend);
    container.read(incognitoProvider);
    await Future<void>.delayed(const Duration(milliseconds: 50));
    expect(await container.read(messagesProvider.notifier).sendMessage('/remember my cat is Tekir'), isTrue);
    expect(backend.calls('/api/memory/explicit/save'), isEmpty);
    expect(_shown(container).last, L10n.t('memory_remember_incognito'));
  });

  test('a private file stays on the screen, and nothing of it is asked from the server', () async {
    final backend = _Backend()
      ..incognito = true
      ..saved = [_user, _answer]
      ..reply = [
        // A marker, not text: it used to end up in front of the answer.
        {'content': '3', 'finish_reason': 'memory_used'},
        {'content': 'a private answer', 'done': true},
      ];
    final container = await _open(backend);
    container.read(incognitoProvider);
    await Future<void>.delayed(const Duration(milliseconds: 50));
    expect(container.read(incognitoProvider), isTrue);

    final notifier = container.read(messagesProvider.notifier);
    final sent = await notifier.sendFile('look',
        fileBytes: Uint8List.fromList([1, 2]), fileName: 'secret.txt');
    expect(sent, isTrue);
    expect(_shown(container), ['q', 'a', 'look', 'a private answer']);
    expect(container.read(messagesProvider).valueOrNull![2].fileLabel, 'secret.txt');

    await notifier.refresh();
    expect(_shown(container), ['q', 'a', 'look', 'a private answer']);
    await notifier.deleteMessage(2);
    expect(backend.calls('/api/messages/delete'), isEmpty);
  });

  test('a message that cannot be sent leaves the conversation as it was', () async {
    final backend = _Backend()..saved = [_user, _answer];
    final container = await _open(backend);
    backend.away = true;
    final sent = await container.read(messagesProvider.notifier).sendMessage('a long text');
    expect(sent, isFalse, reason: 'the composer gives the text back');
    expect(container.read(messagesProvider).hasError, isFalse);
    expect(_shown(container), ['q', 'a']);
    expect(container.read(errorMessageProvider), isNotEmpty);
    expect(container.read(isSendingProvider), isFalse);
  });

  test('an answer that failed keeps its question, a refused message does not', () async {
    final backend = _Backend()
      ..saved = [_user, _answer]
      ..reply = [
        {'error': '⚠️ the provider failed', 'done': true},
      ];
    final container = await _open(backend);
    final notifier = container.read(messagesProvider.notifier);

    // Refused: the server did not save it.
    expect(await notifier.sendMessage('q2'), isFalse);
    expect(_shown(container), ['q', 'a']);

    // Failed: the question is in the chat, with the error as its answer.
    backend.saved = [_user, _answer, _user2, {'role': 'assistant', 'content': '⚠️ failed', 'timestamp': '10:03'}];
    expect(await notifier.sendMessage('q2'), isTrue);
    expect(_shown(container), ['q', 'a', 'q2', '⚠️ failed']);
  });

  test('an upload names its chat', () async {
    final backend = _Backend()
      ..reply = [
        {'content': 'read it', 'done': true},
      ];
    final container = await _open(backend);
    backend.saved = [
      {'role': 'user', 'content': '', 'file_name': 'kira.pdf', 'file_read_pct': 40, 'timestamp': '10:00'},
      {'role': 'assistant', 'content': 'read it', 'timestamp': '10:01'},
    ];
    await container.read(messagesProvider.notifier).sendFile('',
        fileBytes: Uint8List.fromList([1, 2]), fileName: 'kira.pdf');
    final form = backend.calls('/api/send_file/stream').single.data as FormData;
    expect(form.fields.map((f) => '${f.key}=${f.value}'), contains('chat_id=c1'));
    final message = container.read(messagesProvider).valueOrNull!.first;
    expect(message.fileLabel, 'kira.pdf');
    expect(message.fileReadPercent, 40);
  });
}
