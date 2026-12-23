import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/desktop_alert.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/core/notification_service.dart';
import 'package:memo_flutter/core/system_install.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/learning_provider.dart';
import 'package:memo_flutter/providers/models_provider.dart';
import 'package:memo_flutter/providers/new_chat_provider.dart';
import 'package:memo_flutter/providers/permissions_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/providers/tasklist_provider.dart';
import 'package:memo_flutter/screens/app_shell.dart';
import 'package:memo_flutter/screens/calendar_screen.dart';
import 'package:memo_flutter/screens/chat_screen.dart';
import 'package:memo_flutter/screens/developer_screen.dart';
import 'package:memo_flutter/screens/mail_screen.dart';
import 'package:memo_flutter/screens/model_store_screen.dart';
import 'package:memo_flutter/screens/routines_screen.dart';
import 'package:memo_flutter/screens/swarm_screen.dart';
import 'package:memo_flutter/widgets/command_palette.dart';
import 'package:memo_flutter/widgets/launchpad_view.dart';
import 'package:memo_flutter/widgets/notice_card.dart';
import 'package:memo_flutter/widgets/orchestra_config_dialog.dart';
import 'package:memo_flutter/widgets/spotlight_tour.dart';

class _ShellFakeAdapter implements HttpClientAdapter {
  final List<String> requestedPaths = [];
  List<Map<String, dynamic>> calendarEvents = [];
  List<Map<String, dynamic>> chats = [];
  List<Map<String, dynamic>> dueReminders = [];
  List<Map<String, dynamic>> calendarNotices = [];
  final List<StreamController<Uint8List>> calendarStreams = [];
  final List<StreamController<Uint8List>> taskStreams = [];

  /// Refused with 403, like for an account without the permission.
  Set<String> refused = {};

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requestedPaths.add(options.path);

    if (refused.contains(options.path)) {
      return ResponseBody.fromString('{"error":"forbidden"}', 403, headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      });
    }

    if (options.path == '/api/calendar/changes') {
      final c = StreamController<Uint8List>();
      calendarStreams.add(c);
      cancelFuture?.then((_) {
        if (!c.isClosed) c.close();
      });
      return ResponseBody(
        c.stream,
        200,
        headers: {
          Headers.contentTypeHeader: ['text/event-stream'],
        },
      );
    }

    if (options.path == '/api/tasks/events' ||
        options.path == '/api/agent/events' ||
        options.path == '/api/proactive/stream') {
      final c = StreamController<Uint8List>();
      if (options.path == '/api/tasks/events') taskStreams.add(c);
      cancelFuture?.then((_) {
        if (!c.isClosed) c.close();
      });
      return ResponseBody(
        c.stream,
        200,
        headers: {
          Headers.contentTypeHeader: ['text/event-stream'],
        },
      );
    }

    Object data = <String, dynamic>{};
    if (options.path == '/api/calendar/events') {
      data = calendarEvents;
    } else if (options.path == '/api/calendar/reminders') {
      data = dueReminders;
    } else if (options.path == '/api/calendar/notices') {
      data = calendarNotices;
    } else if (options.path == '/api/calendar/settings') {
      data = {'reminder_lead_minutes': 30};
    } else if (options.path == '/api/chats/new') {
      chats = [
        {'id': 'c1', 'title': 'New Chat', 'msg_count': 0},
      ];
      data = {'id': 'c1'};
    } else if (options.path == '/api/chats') {
      data = chats;
    } else if (options.path == '/api/status') {
      data = {'status': 'ok', 'llama_running': false, 'model': ''};
    } else if (options.path == '/api/models' ||
        options.path == '/api/providers' ||
        options.path == '/api/skills' ||
        options.path == '/api/tasklists' ||
        options.path == '/api/tasks/running' ||
        options.path == '/api/mail/accounts' ||
        options.path == '/api/routines' ||
        options.path == '/api/routines/notices' ||
        options.path == '/api/learning/patterns' ||
        options.path == '/api/memory/files') {
      data = <dynamic>[];
    } else if (options.path == '/api/auth/status') {
      data = {'required': false, 'mode': 'none'};
    } else if (options.path == '/api/onboarding/status') {
      data = {'complete': true};
    } else if (options.path == '/api/remote-access') {
      data = {'enabled': false, 'beta': false};
    } else if (options.path == '/api/version') {
      data = {'current': '4.8.0'};
    }

    return ResponseBody.fromString(
      jsonEncode(data),
      200,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      },
    );
  }

  void emitCalendarChange() {
    calendarStreams.last.add(
      Uint8List.fromList(utf8.encode('data: {"changed":true}\n\n')),
    );
  }

  @override
  void close({bool force = false}) {
    for (final c in calendarStreams) {
      if (!c.isClosed) c.close();
    }
  }
}

class _QuietAlert extends DesktopAlert {
  _QuietAlert(super.ref);

  @override
  Future<void> raise({
    required String source,
    required String key,
    required String title,
    required String body,
  }) async {}
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  /// [account] is signed in; without one it is the owner on this computer.
  Future<(_ShellFakeAdapter, MemoApiClient, ProviderContainer)> createHarness({
    AccountPermissions? account,
    Stream<AuthGateInfo>? gate,
  }) async {
    SharedPreferences.setMockInitialValues({
      'memo_setup_complete': true,
      'memo_launchpad_seen': true,
      'memo_tour_seen': true,
      'memo_backend_url': 'http://memo.test',
      if (account != null) 'memo_session_role': 'user',
      if (account != null) memoSessionPermissionsKey: jsonEncode(account.toJson()),
    });
    final prefs = await SharedPreferences.getInstance();
    final adapter = _ShellFakeAdapter();
    final api = MemoApiClient(baseUrl: 'http://memo.test');
    api.dio.httpClientAdapter = adapter;
    final container = ProviderContainer(
      overrides: [
        apiClientProvider.overrideWithValue(api),
        prefsProvider.overrideWithValue(prefs),
        authGateProvider.overrideWith(
          (ref) => gate ?? Stream.value(const AuthGateInfo(AuthGateState.ok)),
        ),
        setupCompleteProvider.overrideWith(
          (ref) => SetupCompleteNotifier(ref, prefs, confirmWithBackend: false),
        ),
        onboardingCheckedProvider.overrideWith((ref) => true),
        launchpadSeenProvider.overrideWith((ref) => LaunchpadSeenNotifier(prefs)),
        tourSeenProvider.overrideWith((ref) => TourSeenNotifier(prefs)),
        connectionStatusProvider.overrideWith((ref) => Stream.value(true)),
        llamaInstalledProvider.overrideWith((ref) async => true),
        desktopAlertProvider.overrideWith(_QuietAlert.new),
        pendingProactiveSuggestionProvider.overrideWith(
          (ref) => const Stream.empty(),
        ),
      ],
    );
    return (adapter, api, container);
  }

  Future<void> disposeHarness(
    WidgetTester tester,
    MemoApiClient api,
    ProviderContainer container,
  ) async {
    await tester.pumpWidget(const SizedBox.shrink());
    await tester.pump(const Duration(milliseconds: 500));
    container.dispose();
    api.dio.close(force: true);
  }

  testWidgets(
    'AppShell only mounts active tab initially, caches visited tabs, and keeps global error toast active',
    (tester) async {
      tester.view.physicalSize = const Size(1280, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      final (_, api, container) = await createHarness();

      await tester.pumpWidget(
        UncontrolledProviderScope(
          container: container,
          child: const MaterialApp(home: AppShell()),
        ),
      );
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 200));

      // Initial startup builds ChatScreen only; deferred tabs are not mounted yet.
      expect(find.byType(ChatScreen, skipOffstage: false), findsOneWidget);
      expect(find.byType(ModelStoreScreen, skipOffstage: false), findsNothing);
      expect(find.byType(CalendarScreen, skipOffstage: false), findsNothing);
      expect(find.byType(RoutinesScreen, skipOffstage: false), findsNothing);
      expect(find.byType(DeveloperScreen, skipOffstage: false), findsNothing);
      expect(find.byType(SwarmScreen, skipOffstage: false), findsNothing);
      expect(find.byType(MailScreen, skipOffstage: false), findsNothing);

      // Global error toast listener on AppShell remains live from frame 1.
      container.read(errorMessageProvider.notifier).state = 'global_boom';
      await tester.pump();
      expect(find.text('global_boom'), findsOneWidget);

      // Visit tab 2 (Model Store nav button) -> builds lazily and caches in IndexedStack.
      await tester.tap(find.byIcon(Icons.memory_outlined));
      await tester.pump();
      expect(find.byType(ModelStoreScreen, skipOffstage: false), findsOneWidget);
      final modelElement = tester.element(
        find.byType(ModelStoreScreen, skipOffstage: false),
      );

      // Switch back to Chat and then back to Models -> same widget element stays mounted.
      await tester.tap(find.byIcon(Icons.chat_bubble_outline));
      await tester.pump();
      expect(find.byType(ModelStoreScreen, skipOffstage: false), findsOneWidget);
      await tester.tap(find.byIcon(Icons.memory_outlined));
      await tester.pump();
      expect(
        tester.element(find.byType(ModelStoreScreen, skipOffstage: false)),
        same(modelElement),
      );

      await disposeHarness(tester, api, container);
    },
    variant: TargetPlatformVariant.only(TargetPlatform.linux),
  );

  // "Start Chat" on the Orchestra card opened the model store, on the agent card
  // an ordinary chat, and a tour came on top of either.
  for (final (action, check) in [
    (
      'launchpad_start_agent',
      (_ShellFakeAdapter adapter, ProviderContainer container) {
        expect(adapter.requestedPaths, contains('/api/chats/new'));
        expect(container.read(pendingAgentChatsProvider), {'c1'});
        expect(container.read(activeTabProvider), 0);
      },
    ),
    (
      'launchpad_set_up_team',
      (_ShellFakeAdapter adapter, ProviderContainer container) {
        expect(find.byType(OrchestraConfigDialog), findsOneWidget);
        expect(container.read(activeTabProvider), 0);
      },
    ),
    (
      'launchpad_open_calendar',
      (_ShellFakeAdapter adapter, ProviderContainer container) {
        expect(container.read(activeTabProvider), calendarTabIndex);
      },
    ),
    (
      'launchpad_just_chat',
      (_ShellFakeAdapter adapter, ProviderContainer container) {
        expect(adapter.requestedPaths, contains('/api/chats/new'));
        expect(container.read(pendingAgentChatsProvider), isEmpty);
        expect(container.read(composerFocusRequestProvider), 1);
      },
    ),
  ]) {
    testWidgets('launchpad: $action does what it says', (tester) async {
      tester.view.physicalSize = const Size(1280, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.reset);
      final (adapter, api, container) = await createHarness();
      await tester.pumpWidget(
        UncontrolledProviderScope(
          container: container,
          child: const MaterialApp(home: AppShell()),
        ),
      );
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 200));
      await container.read(launchpadSeenProvider.notifier).reset();
      await container.read(tourSeenProvider.notifier).resetTour();
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 200));
      expect(find.byType(LaunchpadView), findsOneWidget);

      await tester.ensureVisible(find.text(L10n.t(action)));
      await tester.pump(const Duration(milliseconds: 200));
      await tester.tap(find.text(L10n.t(action)));
      for (var i = 0; i < 5; i++) {
        await tester.pump(const Duration(milliseconds: 200));
      }
      check(adapter, container);
      expect(find.byType(LaunchpadView), findsNothing);
      expect(container.read(launchpadSeenProvider), isTrue);
      expect(find.byType(SpotlightTour), findsNothing);

      await disposeHarness(tester, api, container);
    }, variant: TargetPlatformVariant.only(TargetPlatform.linux));
  }

  testWidgets(
    'Ctrl+K opens the command palette, wherever the focus is, but not over another window',
    (tester) async {
      tester.view.physicalSize = const Size(1280, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      final (_, api, container) = await createHarness();
      await tester.pumpWidget(
        UncontrolledProviderScope(
          container: container,
          child: const MaterialApp(home: AppShell()),
        ),
      );
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 200));

      Future<void> ctrlK() async {
        await tester.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
        await tester.sendKeyEvent(LogicalKeyboardKey.keyK);
        await tester.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
        await tester.pump();
        await tester.pump(const Duration(milliseconds: 400));
      }

      await ctrlK();
      expect(find.byType(CommandPalette), findsOneWidget);
      await tester.sendKeyEvent(LogicalKeyboardKey.escape);
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 400));
      expect(find.byType(CommandPalette), findsNothing);

      showDialog<void>(
        context: tester.element(find.byType(ChatScreen)),
        builder: (_) => const Dialog(child: SizedBox(width: 100, height: 100)),
      );
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 400));
      await ctrlK();
      expect(find.byType(CommandPalette), findsNothing);

      await disposeHarness(tester, api, container);
    },
    variant: TargetPlatformVariant.only(TargetPlatform.linux),
  );

  // A desktop hands over the chat it wrote in, also when Memo's window was opened
  // for the first time and still shows the overview.
  testWidgets('a chat of the desktop is not hidden by the first-run overview', (tester) async {
    tester.view.physicalSize = const Size(1280, 800);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    debugPartOfSystem = true;
    addTearDown(() => debugPartOfSystem = null);
    final (adapter, api, container) = await createHarness();
    await container.read(launchpadSeenProvider.notifier).reset();
    await tester.pumpWidget(
      UncontrolledProviderScope(
        container: container,
        child: const MaterialApp(home: AppShell()),
      ),
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 200));
    expect(find.byType(LaunchpadView), findsOneWidget);

    // Its answer comes after the requests, which need the pumps below.
    unawaited(tester.binding.defaultBinaryMessenger.handlePlatformMessage(
      'memo/desktop',
      const StandardMethodCodec().encodeMethodCall(const MethodCall('openChat', 'a-1')),
      (_) {},
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 200));
    expect(find.byType(LaunchpadView), findsNothing);
    expect(container.read(launchpadSeenProvider), isTrue);
    expect(adapter.requestedPaths, contains('/api/chats/switch'));

    await disposeHarness(tester, api, container);
  });

  // The backend refuses what these pages show, so a button would lead to an error.
  const pages = {
    'model_store': 2,
    'calendar_title': calendarTabIndex,
    'tab_mail': 7,
    'routines_title': routinesTabIndex,
    'tab_dev_gateway': 5,
  };
  for (final (who, account, open) in [
    ('the owner', null, {'model_store', 'calendar_title', 'tab_mail', 'routines_title', 'tab_dev_gateway'}),
    ('an account with nothing ticked', const AccountPermissions(), <String>{}),
    ('an account with the calendar', const AccountPermissions(calendar: true), {'calendar_title'}),
    ('an account with everything', AccountPermissions.allTrue, {'model_store', 'calendar_title', 'routines_title'}),
  ]) {
    testWidgets('$who finds the pages it may open, and no others', (tester) async {
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.reset);
      final (_, api, container) = await createHarness(account: account);
      Future<void> settle() async {
        for (var i = 0; i < 4; i++) {
          await tester.pump(const Duration(milliseconds: 200));
        }
      }

      tester.view.physicalSize = const Size(1280, 800);
      await tester.pumpWidget(
        UncontrolledProviderScope(
          container: container,
          child: const MaterialApp(home: AppShell()),
        ),
      );
      await settle();
      // The rail: every entry has its name as a tooltip.
      for (final page in pages.keys) {
        expect(find.byTooltip(L10n.t(page)), open.contains(page) ? findsOneWidget : findsNothing,
            reason: 'rail: $page');
      }
      expect(find.byTooltip(L10n.t('chats')), findsOneWidget);
      expect(find.byTooltip(L10n.t('settings')), findsOneWidget);
      expect(find.text(L10n.t('engine_open_models')),
          open.contains('model_store') ? findsOneWidget : findsNothing);

      // The command palette; it never listed the developer page.
      container.read(commandPaletteRequestProvider.notifier).state++;
      await settle();
      for (final page in pages.keys.where((p) => p != 'tab_dev_gateway')) {
        await tester.enterText(find.byKey(const Key('palette_field')), L10n.t(page));
        await tester.pump();
        expect(
          find.descendant(of: find.byType(CommandPalette), matching: find.text(L10n.t('palette_kind_page'))),
          open.contains(page) ? findsOneWidget : findsNothing,
          reason: 'palette: $page',
        );
      }
      await tester.sendKeyEvent(LogicalKeyboardKey.escape);
      await settle();

      // The menu of a phone.
      tester.view.physicalSize = const Size(360, 780);
      await settle();
      await tester.tap(find.byIcon(Icons.menu));
      await settle();
      await tester.tap(find.text(L10n.t('mobile_nav_menu_tab')));
      await settle();
      for (final page in pages.keys) {
        expect(
          find.descendant(of: find.byType(Drawer), matching: find.text(L10n.t(page))),
          open.contains(page) ? findsOneWidget : findsNothing,
          reason: 'phone: $page',
        );
      }
      expect(tester.takeException(), isNull);

      await disposeHarness(tester, api, container);
    }, variant: TargetPlatformVariant.only(TargetPlatform.linux));
  }

  testWidgets('what the owner had open is gone when an account without it signs in', (tester) async {
    tester.view.physicalSize = const Size(1280, 800);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    final gate = StreamController<AuthGateInfo>()..add(const AuthGateInfo(AuthGateState.ok));
    final (adapter, api, container) = await createHarness(gate: gate.stream);
    final now = DateTime.now();
    adapter.calendarEvents = [
      {
        'id': 'ev-1',
        'title': 'Dentist',
        'start_time': DateTime(now.year, now.month, now.day, 12).toUtc().toIso8601String(),
      },
    ];
    await tester.pumpWidget(
      UncontrolledProviderScope(
        container: container,
        child: const MaterialApp(home: AppShell()),
      ),
    );
    Future<void> settle() async {
      for (var i = 0; i < 4; i++) {
        await tester.pump(const Duration(milliseconds: 200));
      }
    }

    await settle();
    await tester.tap(find.byTooltip(L10n.t('calendar_title')));
    await settle();
    expect(find.textContaining('Dentist'), findsWidgets);
    adapter.taskStreams.last.add(Uint8List.fromList(utf8.encode(
        'data: {"event":"snapshot","list_id":"t1","chat_id":"c1","phase":"executing","current":"Write to the bank"}\n\n')));
    container.read(browserSessionActiveProvider.notifier).state = true;
    container.read(browserCurrentUrlProvider.notifier).state = 'https://bank.example';
    await settle();
    expect(container.read(chatTasksProvider)['c1']?.current, 'Write to the bank');

    gate.add(const AuthGateInfo(AuthGateState.loginNeeded));
    await settle();
    final prefs = container.read(prefsProvider);
    await prefs.setString('memo_session_role', 'user');
    await saveMyPermissions(prefs, const AccountPermissions(memory: true));
    adapter.refused = {'/api/calendar/events', '/api/calendar/settings', '/api/tasks/events'};
    gate.add(const AuthGateInfo(AuthGateState.ok));
    await settle();

    expect(find.textContaining('Dentist', skipOffstage: false), findsNothing);
    expect(find.byType(CalendarScreen, skipOffstage: false), findsNothing);
    expect(find.byTooltip(L10n.t('calendar_title')), findsNothing);
    expect(container.read(activeTabProvider), 0);
    expect(find.byType(ChatScreen), findsOneWidget);
    // Nothing would ever take these away: the task stream is refused.
    expect(container.read(chatTasksProvider), isEmpty);
    expect(container.read(browserSessionActiveProvider), isFalse);
    expect(container.read(browserCurrentUrlProvider), isNull);

    await disposeHarness(tester, api, container);
    unawaited(gate.close());
  }, variant: TargetPlatformVariant.only(TargetPlatform.linux));

  testWidgets('the menu button of a phone lies on nothing that a page shows', (tester) async {
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    final (_, api, container) = await createHarness();
    await tester.pumpWidget(
      UncontrolledProviderScope(
        container: container,
        child: const MaterialApp(home: AppShell()),
      ),
    );
    Future<void> settle() async {
      for (var i = 0; i < 4; i++) {
        await tester.pump(const Duration(milliseconds: 200));
      }
    }

    await settle();
    final menu = find.byIcon(Icons.menu);
    for (final page in [
      'chats',
      'model_store',
      'calendar_title',
      'tab_mail',
      'routines_title',
      'tab_dev_gateway',
    ]) {
      await tester.tap(menu);
      await settle();
      await tester.tap(find.text(L10n.t('mobile_nav_menu_tab')));
      await settle();
      await tester.tap(
        // The first tab of the drawer is called like the first page.
        find.descendant(of: find.byType(Drawer), matching: find.text(L10n.t(page))).last,
      );
      await settle();
      final button = tester.getRect(menu).inflate(8);
      final texts = find.descendant(
        of: find.byType(IndexedStack).first,
        matching: find.byType(RichText),
      );
      expect(texts, findsWidgets, reason: page);
      for (final element in texts.evaluate()) {
        final box = element.renderObject! as RenderBox;
        final rect = box.localToGlobal(Offset.zero) & box.size;
        expect(rect.overlaps(button), isFalse,
            reason: '$page: "${(element.widget as RichText).text.toPlainText()}"');
      }
    }
    await disposeHarness(tester, api, container);
  }, variant: TargetPlatformVariant.only(TargetPlatform.linux));

  testWidgets(
    'a due calendar reminder shows on every tab and opens the calendar',
    (tester) async {
      tester.view.physicalSize = const Size(1280, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      final (adapter, api, container) = await createHarness();
      adapter.dueReminders = [
        {
          'id': 'ev-1',
          'title': 'Dentist',
          'start_time': '2026-12-24T10:00:00Z',
          'minutes_left': 20,
        },
      ];
      adapter.calendarNotices = [
        {
          'id': 'n1',
          'kind': 'removed',
          'events': [
            {'id': 'ev-2', 'title': 'Meeting', 'start_time': '2026-12-24T14:00:00Z'},
          ],
        },
      ];
      await container.read(authGateProvider.future);
      await tester.pumpWidget(
        UncontrolledProviderScope(
          container: container,
          child: const MaterialApp(home: AppShell()),
        ),
      );
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 200));
      await tester.pump(const Duration(milliseconds: 200));
      expect(find.text('Dentist'), findsOneWidget);
      final cards = find.byType(NoticeCard);
      expect(cards, findsNWidgets(2), reason: 'the reminder and what a message changed');
      expect(tester.getRect(cards.first).overlaps(tester.getRect(cards.last)), isFalse);

      await tester.tap(find.text(L10n.t('reminder_open_calendar')));
      await tester.pump(const Duration(milliseconds: 200));
      expect(find.byType(CalendarScreen), findsOneWidget);

      await disposeHarness(tester, api, container);
    },
    variant: TargetPlatformVariant.only(TargetPlatform.linux),
  );

  testWidgets(
    'AppShell reconciles mobile calendar OS reminders from launch even before visiting CalendarScreen',
    (tester) async {
      tester.view.physicalSize = const Size(1280, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      NotificationService.resetForTest();
      addTearDown(NotificationService.resetForTest);
      final pending = <int, Map<String, dynamic>>{};
      const channel = MethodChannel(
        'dexterous.com/flutter/local_notifications',
      );
      tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(channel, (
        call,
      ) async {
        if (call.method == 'initialize') return true;
        if (call.method == 'pendingNotificationRequests') {
          return pending.values.toList();
        }
        if (call.method == 'zonedSchedule') {
          final a = Map<String, dynamic>.from(call.arguments as Map);
          pending[a['id'] as int] = {
            'id': a['id'],
            'title': a['title'],
            'body': a['body'],
            'payload': a['payload'],
          };
        } else if (call.method == 'cancel') {
          pending.remove((call.arguments as Map)['id']);
        }
        return null;
      });
      addTearDown(
        () => tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
          channel,
          null,
        ),
      );
      await NotificationService.init();

      final (adapter, api, container) = await createHarness();
      final start = DateTime.now()
          .toUtc()
          .add(const Duration(days: 60))
          .toIso8601String();
      adapter.calendarEvents = [
        {'id': 'ev-1', 'title': 'Mobile Launch Reminder', 'start_time': start},
      ];

      tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);
      await tester.pumpWidget(
        UncontrolledProviderScope(
          container: container,
          child: const MaterialApp(home: AppShell()),
        ),
      );
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 200));

      expect(find.byType(CalendarScreen, skipOffstage: false), findsNothing);
      expect(adapter.calendarStreams, isNotEmpty);
      expect(pending.values.single['title'], 'Mobile Launch Reminder');

      adapter.calendarEvents = [
        {'id': 'ev-1', 'title': 'Updated Launch Reminder', 'start_time': start},
      ];
      adapter.emitCalendarChange();
      await tester.pump(const Duration(milliseconds: 200));
      expect(pending.values.single['title'], 'Updated Launch Reminder');

      await disposeHarness(tester, api, container);
    },
    variant: TargetPlatformVariant.only(TargetPlatform.android),
  );
}
