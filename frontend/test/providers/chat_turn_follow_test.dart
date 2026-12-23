import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/models/agent.dart';
import 'package:memo_flutter/providers/agent_provider.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';

const _user = {'role': 'user', 'content': 'q', 'timestamp': '10:00'};
const _answer = {'role': 'assistant', 'content': 'the whole answer', 'timestamp': '10:01'};

/// A backend with one open chat, c1, whose turn the test controls.
class _Backend implements HttpClientAdapter {
  Map<String, dynamic> turn = {'running': false};
  List<Map<String, dynamic>> saved = [];
  bool incognito = false;
  final stopped = <Object?>[];
  final sse = StreamController<Uint8List>();

  @override
  Future<ResponseBody> fetch(RequestOptions o, Stream<Uint8List>? r, Future<void>? c) async {
    ResponseBody json(Object body) => ResponseBody.fromString(jsonEncode(body), 200,
        headers: {Headers.contentTypeHeader: [Headers.jsonContentType]});
    switch (o.path) {
      case '/api/chats/active':
        return json({'id': 'c1'});
      case '/api/chats/switch':
        return json({'ok': 'true'});
      case '/api/chats/cli-provider':
        return json({'cli_provider': ''});
      case '/api/chats/turn':
        return json(turn);
      case '/api/chats/stop':
        stopped.add((o.data as Map)['chat_id']);
        return json({'stopped': true});
      case '/api/incognito':
        return json({'enabled': incognito});
      case '/api/messages':
        return json(saved);
      case '/api/send/stream':
        return ResponseBody(sse.stream, 200);
    }
    return ResponseBody.fromString('not found', 404);
  }

  @override
  void close({bool force = false}) {}
}

Uint8List _chunk(Map<String, Object?> m) =>
    Uint8List.fromList(utf8.encode('data: ${jsonEncode(m)}\n\n'));

Future<void> _wait([int ms = 100]) => Future<void>.delayed(Duration(milliseconds: ms));

Future<ProviderContainer> _open(_Backend backend, {bool streaming = true}) async {
  SharedPreferences.setMockInitialValues({'memo_streaming': streaming});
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

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  test('opening another chat leaves the answer running', () async {
    final backend = _Backend();
    final container = await _open(backend);
    final send = container.read(messagesProvider.notifier).sendMessage('q');
    backend.sse.add(_chunk({'content': 'half', 'done': false}));
    await _wait();
    expect(container.read(streamingContentProvider), 'half');

    await container.read(activeChatIdProvider.notifier).switchTo('c2');
    await _wait();
    expect(backend.stopped, isEmpty, reason: 'nobody pressed stop');
    expect(container.read(isSendingProvider), isFalse);
    expect(container.read(streamingContentProvider), isEmpty);

    backend.sse.add(_chunk({'content': ' more', 'done': false}));
    await send.timeout(const Duration(seconds: 5));
    expect(container.read(streamingContentProvider), isEmpty,
        reason: 'the answer of the chat that was left must not show in this one');
  });

  test('the stop button tells the server which chat to stop', () async {
    final backend = _Backend()..saved = [_user];
    final container = await _open(backend);
    final send = container.read(messagesProvider.notifier).sendMessage('q');
    backend.sse.add(_chunk({'content': 'half', 'done': false}));
    await _wait();
    container.read(messagesProvider.notifier).stopStreaming();
    await _wait();
    expect(backend.stopped, ['c1']);
    await backend.sse.close();
    await send;
  });

  test('a chat that is still answering shows that, and its answer when it is done', () async {
    final backend = _Backend()
      ..turn = {'running': true}
      ..saved = [_user];
    final container = await _open(backend);
    await _wait();
    expect(container.read(chatWorkingProvider), isTrue);
    expect(container.read(chatBusyProvider), isTrue);

    backend.saved = [_user, _answer];
    backend.turn = {'running': false};
    await _wait(2400);
    expect(container.read(chatWorkingProvider), isFalse);
    expect(container.read(messagesProvider).valueOrNull!.last.content, 'the whole answer');
  });

  test('a permission question that was asked meanwhile is shown', () async {
    final backend = _Backend()
      ..turn = {
        'running': true,
        'permission': {'type': 'permission_request', 'request_id': 'r1', 'tool': 'run_command', 'wait_secs': 480},
      }
      ..saved = [_user];
    final questions = <AgentEvent>[];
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
    container.read(agentEventBusProvider).stream.listen(questions.add);
    await container.read(authGateProvider.future);
    await container.read(messagesProvider.future);
    await _wait();
    expect(questions.single.requestId, 'r1');
    expect(questions.single.waitSecs, 480);
  });

  test('a lost connection is not "could not be sent": the answer arrives later', () async {
    final backend = _Backend();
    final container = await _open(backend);
    final send = container.read(messagesProvider.notifier).sendMessage('q');
    backend.sse.add(_chunk({'content': 'half', 'done': false}));
    await _wait();
    backend.turn = {'running': true};
    backend.saved = [_user];
    await backend.sse.close(); // no last chunk
    await send;
    await _wait();
    expect(container.read(errorMessageProvider), isEmpty);
    expect(container.read(isSendingProvider), isFalse);
    expect(container.read(chatWorkingProvider), isTrue);

    backend.saved = [_user, _answer];
    backend.turn = {'running': false};
    await _wait(2400);
    expect(container.read(messagesProvider).valueOrNull!.last.content, 'the whole answer');
    expect(container.read(chatWorkingProvider), isFalse);
  });

  test('with "Streaming" off, permission questions still arrive and the text shows when complete', () async {
    final backend = _Backend();
    final container = await _open(backend, streaming: false);
    final questions = <AgentEvent>[];
    container.read(agentEventBusProvider).stream.listen(questions.add);
    final send = container.read(messagesProvider.notifier).sendMessage('q');
    backend.sse.add(_chunk({
      'finish_reason': 'agent_event',
      'content': jsonEncode({'type': 'permission_request', 'request_id': 'r2', 'tool': 'run_command'}),
    }));
    backend.sse.add(_chunk({'content': 'the text', 'done': false}));
    await _wait();
    expect(questions.single.requestId, 'r2');
    expect(container.read(streamingContentProvider), isEmpty);
    backend.sse.add(_chunk({'content': '', 'done': true, 'finish_reason': 'stop'}));
    await backend.sse.close();
    await send;
    expect(container.read(messagesProvider).valueOrNull!.last.content, 'the text');
  });

  test('after a private message the stop button still reaches the chat that is opened next', () async {
    final backend = _Backend()..incognito = true;
    final container = await _open(backend);
    container.read(incognitoProvider);
    await _wait();
    final send = container.read(messagesProvider.notifier).sendMessage('secret');
    backend.sse.add(_chunk({'content': 'a private answer', 'done': true}));
    await backend.sse.close();
    await send;
    await container.read(incognitoProvider.notifier).toggle();

    backend.turn = {'running': true};
    backend.saved = [_user];
    await container.read(activeChatIdProvider.notifier).switchTo('c1');
    await container.read(messagesProvider.future);
    await _wait();
    expect(container.read(chatWorkingProvider), isTrue);
    container.read(messagesProvider.notifier).stopStreaming();
    await _wait();
    expect(backend.stopped, ['c1']);
  });

  test('switching Incognito off ends the private answer that is being written', () async {
    final backend = _Backend()..incognito = true;
    final container = await _open(backend);
    container.read(incognitoProvider);
    await _wait();
    expect(container.read(incognitoProvider), isTrue);
    final send = container.read(messagesProvider.notifier).sendMessage('secret');
    backend.sse.add(_chunk({'content': 'half', 'done': false}));
    await _wait();
    await container.read(incognitoProvider.notifier).toggle();
    expect(container.read(isSendingProvider), isFalse);
    expect(backend.stopped, isEmpty, reason: 'a private turn ends with its connection');
    await backend.sse.close();
    await send;
  });
}
