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

const _q1 = {'role': 'user', 'content': 'first', 'timestamp': '10:00'};
const _a1 = {'role': 'assistant', 'content': 'one', 'timestamp': '10:01'};
const _q2 = {'role': 'user', 'content': 'secnod', 'timestamp': '10:02'};
const _a2 = {'role': 'assistant', 'content': 'two', 'timestamp': '10:03'};

/// A server that really cuts its chat and writes a new answer.
class _Backend implements HttpClientAdapter {
  List<Map<String, dynamic>> saved = [_q1, _a1, _q2, _a2];
  Map<String, Object?>? attachment;

  /// Sending is refused, as when the server went away in between.
  bool refuse = false;
  final sent = <Object?>[];
  final cuts = <int>[];

  @override
  Future<ResponseBody> fetch(RequestOptions o, Stream<Uint8List>? r, Future<void>? c) async {
    ResponseBody json(Object body, [int status = 200]) =>
        ResponseBody.fromString(jsonEncode(body), status,
            headers: {Headers.contentTypeHeader: [Headers.jsonContentType]});
    switch (o.path) {
      case '/api/chats/active':
        return json({'id': 'c1'});
      case '/api/chats/cli-provider':
        return json({'cli_provider': ''});
      case '/api/chats/turn':
        return json({'running': false});
      case '/api/incognito':
        return json({'enabled': false});
      case '/api/messages':
        return json(saved);
      case '/api/messages/truncate':
        final index = (o.data as Map)['index'] as int;
        cuts.add(index);
        final removed = saved.length - index;
        saved = saved.sublist(0, index);
        return json({'removed': removed, 'attachment': attachment});
      case '/api/send/stream':
      case '/api/send_file/stream':
        if (refuse) return json({'error': 'no'}, 503);
        sent.add(o.data);
        return ResponseBody.fromString(
            'data: ${jsonEncode({'content': 'another answer', 'done': true})}\n\n', 200);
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

  test('try again replaces the last answer', () async {
    final backend = _Backend();
    final container = await _open(backend);
    await container.read(messagesProvider.notifier).askAgain(3);
    expect(backend.cuts, [2]);
    expect(_shown(container), ['first', 'one', 'secnod', 'another answer']);
    expect(container.read(errorMessageProvider), isEmpty);
  });

  test('an edited question is asked again, and what came after it is gone', () async {
    final backend = _Backend();
    final container = await _open(backend);
    await container.read(messagesProvider.notifier).askAgain(0, newText: 'first, corrected');
    expect(backend.cuts, [0]);
    expect(_shown(container), ['first, corrected', 'another answer']);
    expect(jsonEncode(backend.sent.single), contains('first, corrected'));
  });

  test('bubbles that exist only on this screen do not shift the place', () async {
    final backend = _Backend();
    final container = await _open(backend);
    final notifier = container.read(messagesProvider.notifier);
    await notifier.sendMessage('/insight'); // fails here, its bubble stays
    expect(_shown(container).last, '/insight');
    await notifier.askAgain(4); // that bubble: the question before it is meant
    expect(backend.cuts, [2]);
    expect(_shown(container), ['first', 'one', 'secnod', 'another answer']);
  });

  test('the document of the question goes out with it again', () async {
    final backend = _Backend()
      ..attachment = {'name': 'kira.pdf', 'data': base64Encode(utf8.encode('Rent'))};
    final container = await _open(backend);
    await container.read(messagesProvider.notifier).askAgain(2);
    final form = backend.sent.single as FormData;
    expect(form.files.single.value.filename, 'kira.pdf');
    expect(form.fields.map((f) => '${f.key}=${f.value}'), contains('message=secnod'));
  });

  test('a chat that changed on another device is loaded, not cut', () async {
    final backend = _Backend();
    final container = await _open(backend);
    backend.saved = [_q2, _a2];
    await container.read(messagesProvider.notifier).askAgain(0);
    expect(backend.cuts, isEmpty);
    expect(_shown(container), ['secnod', 'two']);
    expect(container.read(errorMessageProvider), L10n.t('ask_again_changed'));
  });

  test('a question that cannot be sent goes back to the composer', () async {
    final backend = _Backend()..refuse = true;
    final container = await _open(backend);
    await container.read(messagesProvider.notifier).askAgain(3);
    final (chatId, draft) = container.read(composerReturnProvider)!;
    expect(chatId, 'c1');
    expect(draft.text, 'secnod');
    expect(_shown(container), ['first', 'one']);
  });

  test('two drafts become one, and neither is lost', () {
    const first = ComposerDraft(text: 'one', filePath: '/a.txt', fileName: 'a.txt');
    final both = first.before(const ComposerDraft(text: 'two'));
    expect(both.text, 'one\n\ntwo');
    expect(both.fileName, 'a.txt');
    expect(first.before(const ComposerDraft()).text, 'one');
  });
}
