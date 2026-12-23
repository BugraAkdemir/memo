import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/memory/answer_memories_sheet.dart';

class _Adapter implements HttpClientAdapter {
  List<Map<String, Object?>> memories = [];
  int memoriesStatus = 200;
  Map<String, Object?> saved = {'ok': true};
  final calls = <(String, Object?)>[];

  @override
  Future<ResponseBody> fetch(RequestOptions o, Stream<Uint8List>? r, Future<void>? c) async {
    ResponseBody json(Object body, [int status = 200]) =>
        ResponseBody.fromString(jsonEncode(body), status,
            headers: {Headers.contentTypeHeader: [Headers.jsonContentType]});
    if (o.method == 'POST') calls.add((o.path, o.data));
    switch (o.path) {
      case '/api/chats/active':
        return json({'id': 'c1'});
      case '/api/messages/memories':
        return json(memories, memoriesStatus);
      case '/api/memory/pinned/update':
        return json({'ok': true});
      case '/api/memory/explicit/save':
        return json(saved);
      case '/api/memory/delete-by-ids':
        return json({'deleted': 1});
    }
    return json({'error': 'not found'}, 404);
  }

  @override
  void close({bool force = false}) {}
}

// Buttons of the test page.
const _open = 'open', _remember = 'remember', _rememberBook = 'remember a book';

const _fact = {'id': 'm1', 'kind': 'fact', 'text': 'Drinks tea', 'date': '2026-10-02T10:00:00Z'};
const _talk = {'id': 'm2', 'kind': 'conversation', 'text': 'I moved to Izmir', 'state': 'changed'};
const _gone = {'id': 'm3', 'kind': 'fact', 'text': 'Has a cat', 'state': 'gone'};

void main() {
  late _Adapter adapter;

  setUp(() => adapter = _Adapter());

  Future<void> pump(WidgetTester tester) async {
    tester.view.physicalSize = const Size(360, 800); // the smallest phone we support
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = adapter;
    final container = ProviderContainer(overrides: [
      apiClientProvider.overrideWithValue(client),
      prefsProvider.overrideWithValue(prefs),
      authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
    ]);
    addTearDown(container.dispose);
    container.listen(authGateProvider, (_, _) {});
    await container.read(authGateProvider.future);
    container.listen(activeChatIdProvider, (_, _) {});
    await tester.pumpWidget(UncontrolledProviderScope(
      container: container,
      child: MaterialApp(
        home: Scaffold(
          body: Consumer(
            builder: (context, ref, _) => Column(
              children: [
                TextButton(
                  onPressed: () => showAnswerMemories(context, chatId: 'c1', index: 1),
                  child: const Text(_open),
                ),
                TextButton(
                  onPressed: () => rememberMessage(context, ref, ' The code is 42. '),
                  child: const Text(_remember),
                ),
                TextButton(
                  onPressed: () => rememberMessage(context, ref, 'x' * 601),
                  child: const Text(_rememberBook),
                ),
              ],
            ),
          ),
        ),
      ),
    ));
    await tester.pumpAndSettle(); // which chat is open
  }

  Future<void> open(WidgetTester tester) async {
    await pump(tester);
    await tester.tap(find.text(_open));
    await tester.pumpAndSettle();
  }

  testWidgets('lists what the memories say, and what became of them', (tester) async {
    adapter.memories = [_fact, _talk, _gone];
    await open(tester);
    expect(find.text('Drinks tea'), findsOneWidget);
    expect(find.text('I moved to Izmir'), findsOneWidget);
    expect(find.textContaining(L10n.t('memories_state_changed')), findsOneWidget);
    expect(find.textContaining(L10n.t('memories_state_gone')), findsOneWidget);
    // Nothing to do with one that is gone.
    expect(find.text(L10n.t('memories_used_forget')), findsNWidgets(2));
    expect(tester.takeException(), isNull);
  });

  testWidgets('a fact is corrected in place', (tester) async {
    adapter.memories = [_fact];
    await open(tester);
    await tester.tap(find.text(L10n.t('edit')));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField), 'Drinks coffee');
    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    final (path, data) = adapter.calls.single;
    expect(path, '/api/memory/pinned/update');
    expect((data as Map)['id'], 'm1');
    expect(data['content'], 'Drinks coffee');
    expect(find.text('Drinks coffee'), findsOneWidget);
    expect(find.textContaining(L10n.t('memories_state_edited')), findsOneWidget);
  });

  testWidgets('correcting something from a chat saves the new sentence first', (tester) async {
    adapter.memories = [_talk];
    await open(tester);
    await tester.tap(find.text(L10n.t('edit')));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField), 'The user lives in Izmir');
    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect([for (final (path, _) in adapter.calls) path],
        ['/api/memory/explicit/save', '/api/memory/delete-by-ids']);
  });

  testWidgets('what could not be saved is not deleted either', (tester) async {
    adapter
      ..memories = [_talk]
      ..saved = {'ok': false, 'reason': 'memory_off'};
    await open(tester);
    await tester.tap(find.text(L10n.t('edit')));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField), 'The user lives in Izmir');
    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect(adapter.calls.single.$1, '/api/memory/explicit/save');
    expect(find.text(L10n.t('remember_this_memory_off')), findsOneWidget);
    expect(find.text('I moved to Izmir'), findsOneWidget);
  });

  testWidgets('forgetting asks once and removes the text', (tester) async {
    adapter.memories = [_fact];
    await open(tester);
    await tester.tap(find.text(L10n.t('memories_used_forget')));
    await tester.pumpAndSettle();
    expect(adapter.calls, isEmpty);
    await tester.tap(find.widgetWithText(FilledButton, L10n.t('memories_used_forget')));
    await tester.pumpAndSettle();
    expect((adapter.calls.single.$2 as Map)['ids'], ['m1']);
    expect(find.text('Drinks tea'), findsNothing);
    expect(find.text(L10n.t('memories_text_removed')), findsOneWidget);
  });

  testWidgets('an old answer and a missing permission are explained', (tester) async {
    await open(tester);
    expect(find.text(L10n.t('memories_used_old')), findsOneWidget);
    await tester.tap(find.byIcon(Icons.close));
    await tester.pumpAndSettle();
    adapter.memoriesStatus = 403;
    await tester.tap(find.text(_open));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('memories_used_no_permission')), findsOneWidget);
  });

  testWidgets('"Remember this" saves the text for its chat, and says so', (tester) async {
    await pump(tester);
    await tester.tap(find.text(_remember));
    await tester.pumpAndSettle();
    final (path, data) = adapter.calls.single;
    expect(path, '/api/memory/explicit/save');
    expect(data, {'content': 'The code is 42.', 'chat_id': 'c1'});
    expect(find.text(L10n.t('remember_this_done')), findsOneWidget);

    await tester.tap(find.text(_rememberBook));
    await tester.pumpAndSettle();
    expect(adapter.calls.length, 1);
  });
}
