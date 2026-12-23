import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/core/theme.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/models/memory_lifecycle.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/chat_sidebar.dart';

class _DownAdapter implements HttpClientAdapter {
  @override
  Future<ResponseBody> fetch(RequestOptions o, Stream<Uint8List>? r, Future<void>? c) async =>
      ResponseBody.fromString('{"error":"down"}', 503,
          headers: {Headers.contentTypeHeader: [Headers.jsonContentType]});
  @override
  void close({bool force = false}) {}
}

String _stamp(DateTime d) {
  String two(int n) => n.toString().padLeft(2, '0');
  return '${d.year}-${two(d.month)}-${two(d.day)} ${two(d.hour)}:${two(d.minute)}';
}

/// A small server with three chats.
class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://memo.test') {
    dio.httpClientAdapter = _DownAdapter();
  }

  final chats = <String, String>{
    'c1': 'Şifre sorusu',
    'c2': 'Dinner plans',
    'c3': 'Old trip',
  };
  final pinned = <String>{};
  final deleted = <String>[];
  final forgotten = <String>[];
  ChatMemories kept = const ChatMemories();
  final searched = <String>[];
  final renamed = <String>[];
  String open = 'c1';
  bool refuseDelete = false;

  @override
  Future<List<ChatSession>> listChats() async => [
        for (final e in chats.entries)
          ChatSession(
            id: e.key,
            title: e.value,
            createdAt: '',
            updatedAt: e.key == 'c3' ? '2020-01-02 03:04' : _stamp(DateTime.now()),
            msgCount: 4,
            pinned: pinned.contains(e.key),
          ),
      ];

  @override
  Future<String> getActiveChatId() async => open;

  @override
  Future<void> switchChat(String id) async => open = id;

  @override
  Future<List<ChatMessage>> getMessages({String? chatId}) async => const [];

  @override
  Future<bool> getIncognito() async => false;

  @override
  Future<ChatMemories> memoriesFromChat(String chatId) async => kept;

  @override
  Future<void> deleteChat(String id, {bool forgetMemories = false}) async {
    if (refuseDelete) throw StateError('no');
    deleted.add(id);
    if (forgetMemories) forgotten.add(id);
    chats.remove(id);
  }

  @override
  Future<void> renameChat(String id, String title) async {
    renamed.add(title);
    chats[id] = title;
  }

  @override
  Future<void> pinChat(String id, bool pin) async => pin ? pinned.add(id) : pinned.remove(id);

  @override
  Future<List<ChatSearchHit>> searchChats(String query) async {
    searched.add(query);
    return const [
      ChatSearchHit(chatId: 'c2', title: 'Dinner plans', snippet: 'a recipe for lentil soup'),
      ChatSearchHit(chatId: 'gone', title: 'Not in the list', snippet: 'lentil'),
    ];
  }
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  tearDown(() => MemoTheme.activate(const Appearance(), Brightness.light));

  late _Api api;
  late ProviderContainer container;

  Future<void> pump(WidgetTester tester, {double textScale = 1}) async {
    tester.view.physicalSize = const Size(900, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    L10n.setLocale(MemoLocale.en);
    api = _Api();
    container = ProviderContainer(overrides: [
      prefsProvider.overrideWithValue(prefs),
      apiClientProvider.overrideWithValue(api),
      authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
    ]);
    addTearDown(container.dispose);
    container.listen(authGateProvider, (_, _) {});
    await container.read(authGateProvider.future);
    await tester.pumpWidget(UncontrolledProviderScope(
      container: container,
      child: MaterialApp(
        theme: MemoTheme.themeData,
        home: MediaQuery(
          data: MediaQueryData(size: const Size(900, 800), textScaler: TextScaler.linear(textScale)),
          child: const Scaffold(body: Row(children: [ChatSidebar(), Expanded(child: SizedBox())])),
        ),
      ),
    ));
    await tester.pumpAndSettle();
  }

  Future<void> dispose(WidgetTester tester) async {
    await tester.pumpWidget(const SizedBox.shrink());
    container.dispose();
    await tester.pump(const Duration(seconds: 1));
  }

  String? active() => container.read(activeChatIdProvider).valueOrNull;

  Finder bin(String title) => find.descendant(
        of: find.ancestor(of: find.text(title), matching: find.byType(GestureDetector)).first,
        matching: find.byIcon(Icons.delete_outline),
      );

  testWidgets('a deleted chat leaves the list at once, the server hears of it after the time to undo',
      (tester) async {
    await pump(tester);
    await tester.tap(bin('Şifre sorusu'));
    await tester.pumpAndSettle();
    expect(find.text('Şifre sorusu'), findsNothing);
    expect(find.text(L10n.t('chat_deleted')), findsOneWidget);
    expect(active(), 'c2', reason: 'the deleted chat was open: the next one opens');
    expect(api.deleted, isEmpty);

    await tester.pump(const Duration(seconds: 8));
    await tester.pumpAndSettle();
    expect(api.deleted, ['c1']);
    expect(find.text(L10n.t('chat_deleted')), findsNothing);
    expect(find.text('Dinner plans'), findsOneWidget);
    await dispose(tester);
  });

  testWidgets('what was learned in the chat goes with it only when asked to', (tester) async {
    await pump(tester);
    api.kept = const ChatMemories(facts: 2, messages: 5);

    await tester.tap(bin('Şifre sorusu'));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('cancel')));
    await tester.pumpAndSettle();
    expect(find.text('Şifre sorusu'), findsOneWidget, reason: 'cancelled');

    await tester.tap(bin('Şifre sorusu'));
    await tester.pumpAndSettle();
    await tester.tap(find.byType(CheckboxListTile));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('delete')));
    await tester.pumpAndSettle();
    expect(find.text('Şifre sorusu'), findsNothing);
    expect(find.text(L10n.t('chat_deleted')), findsOneWidget, reason: 'Undo is still offered');

    await tester.pump(const Duration(seconds: 8));
    await tester.pumpAndSettle();
    expect(api.deleted, ['c1']);
    expect(api.forgotten, ['c1']);
    await dispose(tester);
  });

  testWidgets('undo brings the chat back and opens it again', (tester) async {
    await pump(tester);
    await tester.tap(bin('Şifre sorusu'));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('chat_undo')));
    await tester.pumpAndSettle();
    expect(find.text('Şifre sorusu'), findsOneWidget);
    expect(active(), 'c1');
    await tester.pump(const Duration(seconds: 10));
    expect(api.deleted, isEmpty);
    await dispose(tester);
  });

  testWidgets('an app that is closed before the time is over keeps the chat', (tester) async {
    await pump(tester);
    await tester.tap(bin('Şifre sorusu'));
    await tester.pumpAndSettle();
    await dispose(tester);
    await tester.pump(const Duration(seconds: 10));
    expect(api.deleted, isEmpty);
  });

  testWidgets('a chat the server will not delete comes back', (tester) async {
    await pump(tester);
    api.refuseDelete = true;
    await tester.tap(bin('Şifre sorusu'));
    await tester.pump(const Duration(seconds: 8));
    await tester.pumpAndSettle();
    expect(find.text('Şifre sorusu'), findsOneWidget);
    expect(container.read(errorMessageProvider), isNotEmpty);
    await dispose(tester);
  });

  testWidgets('a chat that is used again is not deleted', (tester) async {
    await pump(tester);
    await container.read(chatDeletionProvider.notifier).remove('c2');
    await tester.pumpAndSettle();
    await container.read(activeChatIdProvider.notifier).switchTo('c2');
    await tester.pump(const Duration(seconds: 10));
    await tester.pumpAndSettle();
    expect(api.deleted, isEmpty);
    expect(find.text('Dinner plans'), findsOneWidget);
    await dispose(tester);
  });

  testWidgets('titles are filtered at once, messages are searched from two letters on', (tester) async {
    await pump(tester);
    final field = find.byKey(const Key('chat_search_field'));
    await tester.enterText(field, 's');
    await tester.pump(const Duration(seconds: 1));
    expect(api.searched, isEmpty);

    await tester.enterText(field, 'sifre');
    await tester.pump();
    expect(find.text('Şifre sorusu'), findsOneWidget);
    expect(find.text('Old trip'), findsNothing);

    await tester.enterText(field, 'lentil');
    await tester.pump(const Duration(milliseconds: 300));
    await tester.pumpAndSettle();
    expect(api.searched, ['lentil'], reason: 'not once per letter');
    expect(find.text(L10n.t('chat_search_in_messages')), findsOneWidget);
    expect(find.text('Dinner plans'), findsOneWidget);
    expect(find.text('a recipe for lentil soup', findRichText: true), findsOneWidget);
    expect(find.text('Not in the list'), findsNothing);

    await tester.tap(find.text('Dinner plans'));
    await tester.pumpAndSettle();
    expect(active(), 'c2');

    await tester.tap(find.byTooltip(L10n.t('chat_search_clear')));
    await tester.pumpAndSettle();
    expect(find.text('Old trip'), findsOneWidget);
    await dispose(tester);
  });

  testWidgets('while renaming, the cross drops the new name and the check keeps it', (tester) async {
    await pump(tester);
    Future<void> type(String name) async {
      await tester.tap(find.text('Dinner plans'), buttons: kSecondaryButton);
      await tester.pumpAndSettle();
      await tester.tap(find.text(L10n.t('rename')));
      await tester.pumpAndSettle();
      await tester.enterText(find.widgetWithText(TextField, 'Dinner plans'), name);
      await tester.pumpAndSettle();
    }

    await type('Wrong name');
    await tester.tap(find.byIcon(Icons.close));
    await tester.pumpAndSettle();
    expect(api.renamed, isEmpty);
    expect(find.text('Dinner plans'), findsOneWidget);

    await type('Lunch plans');
    await tester.tap(find.byIcon(Icons.check));
    await tester.pumpAndSettle();
    expect(api.renamed, ['Lunch plans']);
    await dispose(tester);
  });

  testWidgets('nothing found says so', (tester) async {
    await pump(tester);
    await tester.enterText(find.byKey(const Key('chat_search_field')), 'x');
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('chat_search_none')), findsOneWidget);
    await dispose(tester);
  });

  testWidgets('a pinned chat stands on top', (tester) async {
    await pump(tester);
    expect(find.text(L10n.t('chat_group_today')), findsOneWidget);
    expect(find.text(L10n.t('chat_group_older')), findsOneWidget);
    expect(find.text(L10n.t('chat_group_pinned')), findsNothing);

    await tester.tap(find.text('Old trip'), buttons: kSecondaryButton);
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('chat_pin')));
    await tester.pumpAndSettle();
    expect(api.pinned, {'c3'});
    expect(find.text(L10n.t('chat_group_pinned')), findsOneWidget);
    expect(find.text(L10n.t('chat_group_older')), findsNothing);
    expect(tester.getTopLeft(find.text('Old trip')).dy,
        lessThan(tester.getTopLeft(find.text('Şifre sorusu')).dy));
    await dispose(tester);
  });

  testWidgets('Enter opens the first chat that was found, Escape empties the search', (tester) async {
    await pump(tester);
    final field = find.byKey(const Key('chat_search_field'));
    await tester.enterText(field, 'dinner');
    await tester.pump();
    await tester.testTextInput.receiveAction(TextInputAction.search);
    await tester.pumpAndSettle();
    expect(active(), 'c2');
    await tester.tap(field);
    await tester.pump();
    await tester.sendKeyEvent(LogicalKeyboardKey.escape);
    await tester.pumpAndSettle();
    expect(find.text('Old trip'), findsOneWidget);
    await dispose(tester);
  });

  for (final design in MemoDesign.values) {
    testWidgets('${design.name}: list, search and undo fit at the largest text size', (tester) async {
      MemoTheme.activate(Appearance(design: design), Brightness.light);
      await pump(tester, textScale: 1.3);
      expect(tester.takeException(), isNull);
      expect(find.text('Old trip'), findsOneWidget);
      await tester.tap(bin('Şifre sorusu'));
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);
      await tester.enterText(find.byKey(const Key('chat_search_field')), 'lentil');
      await tester.pump(const Duration(milliseconds: 300));
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);
      expect(find.text('Dinner plans'), findsOneWidget);
      await dispose(tester);
    });
  }
}
