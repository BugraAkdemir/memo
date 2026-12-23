import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/core/theme.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/command_palette.dart';

class _DownAdapter implements HttpClientAdapter {
  @override
  Future<ResponseBody> fetch(RequestOptions o, Stream<Uint8List>? r, Future<void>? c) async =>
      ResponseBody.fromString('{"error":"down"}', 503,
          headers: {Headers.contentTypeHeader: [Headers.jsonContentType]});
  @override
  void close({bool force = false}) {}
}

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://memo.test') {
    dio.httpClientAdapter = _DownAdapter();
  }
  String open = 'c0';

  @override
  Future<List<ChatSession>> listChats() async => [
        for (var i = 0; i < 12; i++)
          ChatSession(id: 'c$i', title: 'Topic number $i', createdAt: '', updatedAt: '', msgCount: 1),
      ];
  @override
  Future<String> getActiveChatId() async => open;
  @override
  Future<void> switchChat(String id) async => open = id;
  @override
  Future<List<ChatMessage>> getMessages({String? chatId}) async => const [];
  @override
  Future<bool> getIncognito() async => false;
}

PaletteItem _item(String title, {String kind = 'Command', bool onlyInSearch = false, void Function()? run}) =>
    PaletteItem(icon: Icons.add, title: title, kind: kind, onlyInSearch: onlyInSearch, run: run ?? () {});

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  tearDown(() => MemoTheme.activate(const Appearance(), Brightness.light));

  List<String> titles(List<PaletteItem> items) => [for (final i in items) i.title];

  test('the best match comes first, and Turkish letters do not matter', () {
    final items = [
      _item('Sohbet hafızası'),
      _item('Yeni Hafıza notu'),
      _item('Hafıza', kind: 'Ayarlar'),
      _item('Eski sohbet', kind: 'Sohbet', onlyInSearch: true),
    ];
    expect(titles(filterPalette(items, 'HAFIZA')), ['Hafıza', 'Sohbet hafızası', 'Yeni Hafıza notu']);
    expect(titles(filterPalette(items, 'ayar hafiza')), ['Hafıza']);
    expect(titles(filterPalette(items, 'eski')), ['Eski sohbet']);
    expect(titles(filterPalette(items, '  ')), ['Sohbet hafızası', 'Yeni Hafıza notu', 'Hafıza']);
    expect(filterPalette(items, 'zzz'), isEmpty);
  });

  Future<void> press(WidgetTester tester, LogicalKeyboardKey key) async {
    await tester.sendKeyEvent(key);
    await tester.pumpAndSettle();
  }

  group('keyboard', () {
    late List<String> ran;

    Future<void> pump(WidgetTester tester, {double width = 1000}) async {
      tester.view.physicalSize = Size(width, 700);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      L10n.setLocale(MemoLocale.en);
      ran = [];
      await tester.pumpWidget(MaterialApp(
        theme: MemoTheme.themeData,
        home: Builder(
          builder: (context) => Scaffold(
            body: TextButton(
              onPressed: () => showCommandPalette(context, [
                for (var i = 0; i < 40; i++) _item('Entry $i', run: () => ran.add('Entry $i')),
              ]),
              child: const Icon(Icons.search),
            ),
          ),
        ),
      ));
      await tester.tap(find.byIcon(Icons.search));
      await tester.pumpAndSettle();
    }

    testWidgets('arrows and Enter run an entry after the palette is closed', (tester) async {
      await pump(tester);
      await press(tester, LogicalKeyboardKey.arrowDown);
      await press(tester, LogicalKeyboardKey.arrowDown);
      await press(tester, LogicalKeyboardKey.arrowUp);
      await press(tester, LogicalKeyboardKey.enter);
      expect(find.byType(CommandPalette), findsNothing);
      expect(ran, ['Entry 1']);
    });

    testWidgets('the selected entry stays in sight', (tester) async {
      await pump(tester);
      await press(tester, LogicalKeyboardKey.arrowUp); // round to the last one
      expect(find.text('Entry 39').hitTestable(), findsOneWidget);
      await press(tester, LogicalKeyboardKey.arrowDown);
      expect(find.text('Entry 0').hitTestable(), findsOneWidget);
    });

    testWidgets('typing narrows the list; Escape closes it and does nothing', (tester) async {
      await pump(tester);
      await tester.enterText(find.byKey(const Key('palette_field')), 'entry 17');
      await tester.pump();
      expect(find.text('Entry 17'), findsOneWidget);
      expect(find.text('Entry 1'), findsNothing);
      await tester.enterText(find.byKey(const Key('palette_field')), 'nothing like this');
      await tester.pump();
      expect(find.text(L10n.t('palette_none')), findsOneWidget);
      await press(tester, LogicalKeyboardKey.escape);
      expect(find.byType(CommandPalette), findsNothing);
      expect(ran, isEmpty);
    });

    testWidgets('works with a finger on a phone', (tester) async {
      await pump(tester, width: 360);
      expect(tester.takeException(), isNull);
      await tester.tap(find.text('Entry 3'));
      await tester.pumpAndSettle();
      expect(ran, ['Entry 3']);
    });
  });

  testWidgets('opens a chat, a design and light or dark', (tester) async {
    tester.view.physicalSize = const Size(1000, 700);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    L10n.setLocale(MemoLocale.en);
    final container = ProviderContainer(overrides: [
      prefsProvider.overrideWithValue(prefs),
      apiClientProvider.overrideWithValue(_Api()),
      authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
    ]);
    addTearDown(container.dispose);
    container.listen(authGateProvider, (_, _) {});
    await container.read(authGateProvider.future);
    await container.read(chatListProvider.future);
    await container.read(activeChatIdProvider.future);
    final tabs = <int>[];
    var modelAsked = 0;
    await tester.pumpWidget(UncontrolledProviderScope(
      container: container,
      child: MaterialApp(
        home: Consumer(
          builder: (context, ref, _) => Scaffold(
            body: TextButton(
              onPressed: () => showCommandPalette(
                context,
                paletteItems(context, ref, openTab: tabs.add, switchModel: () => modelAsked++),
              ),
              child: const Icon(Icons.bolt),
            ),
          ),
        ),
      ),
    ));

    Future<void> run(String query) async {
      await tester.tap(find.byIcon(Icons.bolt));
      await tester.pumpAndSettle();
      await tester.enterText(find.byKey(const Key('palette_field')), query);
      await tester.pump();
      await press(tester, LogicalKeyboardKey.enter);
    }

    await tester.tap(find.byIcon(Icons.bolt));
    await tester.pumpAndSettle();
    expect(find.text('Topic number 0'), findsOneWidget);
    expect(find.text('Topic number 11', skipOffstage: false), findsNothing,
        reason: 'only the latest chats before something is typed');
    await press(tester, LogicalKeyboardKey.escape);

    await run('number 11');
    expect(container.read(activeChatIdProvider).valueOrNull, 'c11');
    expect(tabs, [0], reason: 'the chat tab comes to the front');

    await run('design console');
    expect(container.read(appearanceProvider).design, MemoDesign.console);

    await run(L10n.t('theme_dark'));
    expect(container.read(themeModeProvider), 'dark');

    await run(L10n.t('switch_model'));
    expect(modelAsked, 1);

    await run(L10n.t('calendar_title'));
    expect(tabs.last, 3);

    await tester.pumpWidget(const SizedBox.shrink());
    container.dispose();
    await tester.pump(const Duration(seconds: 1));
  });
}
