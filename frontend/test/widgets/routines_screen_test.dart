import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/desktop_alert.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/routine_example.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/permissions_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/screens/app_shell.dart' show activeTabProvider, routinesTabIndex;
import 'package:memo_flutter/screens/routines_screen.dart';
import 'package:memo_flutter/widgets/notice_card.dart';
import 'package:memo_flutter/widgets/routine_notice_card.dart';
import 'package:shared_preferences/shared_preferences.dart';

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://fixture.invalid');

  List<Map<String, dynamic>> routines = [];
  List<Map<String, dynamic>> notices = [];
  Map<String, dynamic> draft = {};
  Map<String, dynamic> channels = {
    'whatsapp': true,
    'whatsapp_self_jid': 'me@s.whatsapp.net',
    'telegram': true,
  };
  Map<String, dynamic>? created;
  String? createdTarget;
  Map<String, dynamic>? updated;
  final started = <String>[];
  final seen = <String>[];

  /// The backend's answer to an account without the routines permission.
  bool refuses = false;

  @override
  Future<List<Map<String, dynamic>>> getRoutines() async =>
      refuses ? throw Exception('403') : routines;

  @override
  Future<List<Map<String, dynamic>>> getRoutineNotices() async => notices;

  @override
  Future<Map<String, dynamic>> getRoutineChannels() async => channels;

  @override
  Future<List<dynamic>> getWhatsAppChats() async => [
        {'jid': 'fam@g.us', 'display_name': 'Family'},
        {'jid': 'ali@s.whatsapp.net', 'display_name': 'Ali'},
      ];

  @override
  Future<Map<String, dynamic>> parseRoutineText(String text) async => draft;

  @override
  Future<Map<String, dynamic>> createRoutine({
    required String originalText,
    required Map<String, dynamic> draft,
    String whatsAppTargetJid = '',
    bool autoApproveTools = false,
  }) async {
    created = draft;
    createdTarget = whatsAppTargetJid;
    return {'id': 'r1', 'enabled': true};
  }

  @override
  Future<Map<String, dynamic>> updateRoutine(Map<String, dynamic> routine) async {
    updated = routine;
    return {'id': routine['id']};
  }

  @override
  Future<void> runRoutineNow(String id) async => started.add(id);

  @override
  Future<void> routineNoticeSeen(String id) async {
    seen.add(id);
    notices = [];
  }
}

/// Who is signed in; nobody unless a test says so.
late SharedPreferences _prefs;

Future<void> _signIn(AccountPermissions may) async {
  await _prefs.setString('memo_session_role', 'user');
  await saveMyPermissions(_prefs, may);
}

class _Alert extends DesktopAlert {
  _Alert(super.ref);
  final raised = <String>[];

  @override
  Future<void> raise({
    required String source,
    required String key,
    required String title,
    required String body,
  }) async =>
      raised.add(title);

  @override
  Future<void> clear(String source) async {}
}

Map<String, dynamic> _draft({List<int> days = const [], String source = 'none'}) => {
      'time_of_day': '18:00',
      'weekdays': days,
      'prompt': 'Summarise',
      'needs_agent_mode': false,
      'context_source_type': source,
      'delivery_whatsapp': false,
      'delivery_telegram': false,
    };

Map<String, dynamic> _saved({Map<String, dynamic> more = const {}}) => {
      'id': 'r1',
      'enabled': true,
      'prompt': 'Morning plan',
      'schedule': {'time_of_day': '08:00', 'weekdays': [1, 2, 3, 4, 5]},
      'context_source': {'type': 'none'},
      ...more,
    };

void main() {
  late _Api api;
  late _Alert alert;
  late ProviderContainer container;

  Future<void> mount(
    WidgetTester tester,
    Widget child, {
    int tab = 0,
    Stream<AuthGateInfo>? gate,
  }) async {
    await tester.binding.setSurfaceSize(const Size(900, 1600));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    container = ProviderContainer(
      overrides: [
        apiClientProvider.overrideWithValue(api),
        desktopAlertProvider.overrideWith((ref) => alert = _Alert(ref)),
        activeTabProvider.overrideWith((ref) => tab),
        authGateProvider.overrideWith(
          (ref) => gate ?? Stream.value(const AuthGateInfo(AuthGateState.ok)),
        ),
        prefsProvider.overrideWithValue(_prefs),
      ],
    );
    addTearDown(container.dispose);
    container.listen(authGateProvider, (_, _) {}); // AppShell holds it in the app
    await container.read(authGateProvider.future);
    await tester.pumpWidget(
      UncontrolledProviderScope(
        container: container,
        child: MaterialApp(home: Scaffold(body: child)),
      ),
    );
    await tester.pump();
    await tester.pump();
  }

  setUp(() async {
    api = _Api();
    SharedPreferences.setMockInitialValues({});
    _prefs = await SharedPreferences.getInstance();
  });

  Future<void> describe(WidgetTester tester, Map<String, dynamic> draft) async {
    api.draft = draft;
    await mount(tester, const RoutinesScreen());
    await tester.enterText(find.byType(TextField), 'something');
    await tester.tap(find.text(L10n.t('send')));
    await tester.pumpAndSettle();
  }

  Finder chip(String label) =>
      find.ancestor(of: find.text(label), matching: find.byType(FilterChip));

  testWidgets('the card shows the days it understood, and they can be changed', (tester) async {
    await describe(tester, _draft(days: [1, 2, 3, 4, 5]));
    expect(find.text('${L10n.t('routines_weekdays')} 18:00'), findsOneWidget);

    await tester.tap(chip(L10n.t('day_short_fri')));
    await tester.pumpAndSettle();
    expect(find.text('${L10n.t('routines_weekdays')} 18:00'), findsNothing);
    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect(api.created!['weekdays'], [1, 2, 3, 4]);
  });

  testWidgets('a ready-made routine fills the form and can be saved', (tester) async {
    await mount(tester, const RoutinesScreen());
    for (final e in routineExamples) {
      expect(find.text(e.title), findsOneWidget);
      expect(find.text(e.description), findsOneWidget);
      // A key without a text would show the key itself.
      expect(e.toDraft()['prompt'], isNot(startsWith('routines_example_')));
    }
    await tester.tap(find.text(L10n.t('routines_example_week_title')));
    await tester.pumpAndSettle();
    expect(api.created, isNull, reason: 'it is only a start');
    expect(find.text('${L10n.t('day_short_sun')} 18:00'), findsOneWidget);

    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect(api.created!['context_source_type'], 'insight');
    expect(api.created!['weekdays'], [0]);
    expect(api.created!['prompt'], L10n.t('routines_example_week_prompt'));
  });

  testWidgets('with routines there, the ready-made ones are one tap away', (tester) async {
    api.routines = [_saved()];
    await mount(tester, const RoutinesScreen());
    expect(find.text(routineExamples.last.title), findsNothing);
    await tester.tap(find.text(L10n.t('routines_examples')));
    await tester.pumpAndSettle();
    expect(find.text(routineExamples.last.title), findsOneWidget);
  });

  testWidgets('nothing has to be connected to save a routine', (tester) async {
    api.channels = {'whatsapp': false, 'telegram': false};
    await describe(tester, {..._draft(), 'not_connected': ['telegram']});
    expect(
      find.text(L10n.t('routines_asked_not_connected', {'channel': 'Telegram'})),
      findsOneWidget,
    );
    final off = tester.widget<FilterChip>(
      chip(L10n.t('routines_not_connected', {'channel': 'WhatsApp'})),
    );
    expect(off.onSelected, isNull);
    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect(api.created!['delivery_whatsapp'], false);
    expect(api.createdTarget, '');
  });

  testWidgets('the chat that is read is not the chat that is written to', (tester) async {
    await describe(tester, _draft(source: 'whatsapp'));
    // It has to be told which chat to read first.
    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('routines_need_source')), findsOneWidget);
    expect(api.created, isNull);

    await tester.tap(find.byType(DropdownButton<String>));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Family').last);
    await tester.pumpAndSettle();
    await tester.tap(chip('WhatsApp'));
    await tester.pumpAndSettle();
    expect(find.byType(DropdownButton<String>), findsNWidgets(2));
    expect(find.text(L10n.t('routines_others_see')), findsNothing, reason: 'it goes to oneself');

    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect(api.created!['whatsapp_source_jid'], 'fam@g.us');
    expect(api.created!['whatsapp_source_name'], 'Family');
    expect(api.created!['delivery_whatsapp'], true);
    expect(api.createdTarget, 'me@s.whatsapp.net');
  });

  testWidgets('a saved routine shows its days, its failure and its last result', (tester) async {
    api.routines = [
      _saved(more: {
        'last_generated_content': 'Two meetings today.',
        'last_generated_at': '2026-12-22T08:00:00Z',
        'last_error': 'The allowance ran out.',
        'last_attempt_at': '2026-12-23T08:00:00Z',
      }),
    ];
    await mount(tester, const RoutinesScreen());
    expect(find.textContaining('${L10n.t('routines_weekdays')} 08:00'), findsOneWidget);
    expect(find.textContaining('The allowance ran out.'), findsOneWidget);
    expect(find.text('Two meetings today.'), findsNothing);

    await tester.tap(find.textContaining(L10n.t('routines_last_result')));
    await tester.pumpAndSettle();
    expect(find.text('Two meetings today.'), findsOneWidget);

    await tester.tap(find.text(L10n.t('routines_run_now')));
    await tester.pumpAndSettle();
    expect(api.started, ['r1']);
  });

  testWidgets('a saved routine can be edited', (tester) async {
    api.routines = [_saved()];
    await mount(tester, const RoutinesScreen());
    await tester.tap(find.text(L10n.t('edit')));
    await tester.pumpAndSettle();
    await tester.enterText(find.widgetWithText(TextField, 'Morning plan'), 'Shorter plan');
    await tester.tap(chip(L10n.t('day_short_sat')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect(api.updated!['prompt'], 'Shorter plan');
    expect(api.updated!['schedule'], {'time_of_day': '08:00', 'weekdays': [1, 2, 3, 4, 5, 6]});
  });

  testWidgets('an open form keeps what was changed when it leaves the screen', (tester) async {
    api.routines = [
      _saved(),
      for (var i = 2; i < 12; i++) _saved(more: {'id': 'r$i', 'prompt': 'Plan $i'}),
    ];
    await mount(tester, const RoutinesScreen());
    await tester.binding.setSurfaceSize(const Size(900, 500));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('edit')).first);
    await tester.pumpAndSettle();
    await tester.enterText(find.widgetWithText(TextField, 'Morning plan'), 'Shorter plan');
    FocusManager.instance.primaryFocus?.unfocus(); // a field in use is kept anyway
    await tester.pumpAndSettle();

    final page = find.byType(Scrollable).first;
    await tester.drag(page, const Offset(0, -3000));
    await tester.pumpAndSettle();
    expect(find.text('Shorter plan').hitTestable(), findsNothing);
    await tester.drag(page, const Offset(0, 3000));
    await tester.pumpAndSettle();
    expect(find.widgetWithText(TextField, 'Shorter plan'), findsOneWidget);
  });

  /// A narrow window and large letters; what does not fit fails the test.
  Future<void> onAPhone(WidgetTester tester) async {
    tester.platformDispatcher.textScaleFactorTestValue = 1.3;
    addTearDown(tester.platformDispatcher.clearTextScaleFactorTestValue);
    await tester.binding.setSurfaceSize(const Size(360, 1600));
    await tester.pumpAndSettle();
  }

  // The backend refuses all of it: a routine runs as the agent.
  testWidgets('without the Agent permission routines can be read and deleted', (tester) async {
    await _signIn(const AccountPermissions(routines: true));
    api.routines = [
      _saved(more: {'last_generated_content': 'Two meetings today.'}),
    ];
    await mount(tester, const RoutinesScreen());
    expect(
      find.text(L10n.t('routines_needs_agent', {'perm': L10n.t('accounts_perm_agent')})),
      findsOneWidget,
    );
    expect(find.byType(TextField), findsNothing);
    for (final key in ['send', 'routines_run_now', 'edit', 'routines_examples']) {
      expect(find.text(L10n.t(key)), findsNothing, reason: key);
    }
    expect(tester.widget<Switch>(find.byType(Switch)).onChanged, isNull);
    await onAPhone(tester);

    expect(find.text(L10n.t('delete')), findsOneWidget);
    await tester.tap(find.textContaining(L10n.t('routines_last_result')));
    await tester.pumpAndSettle();
    expect(find.text('Two meetings today.'), findsOneWidget);
  });

  testWidgets('what one account saw is gone when the next one may not see it', (tester) async {
    final gate = StreamController<AuthGateInfo>()..add(const AuthGateInfo(AuthGateState.ok));
    api.routines = [_saved(more: {'prompt': 'Call the bank'})];
    await mount(tester, const RoutinesScreen(), gate: gate.stream);
    expect(find.text('Call the bank'), findsOneWidget);

    api.refuses = true;
    for (final state in [AuthGateState.loginNeeded, AuthGateState.ok]) {
      gate.add(AuthGateInfo(state));
      await tester.pumpAndSettle();
    }
    expect(find.text('Call the bank'), findsNothing);
    unawaited(gate.close());
  });

  testWidgets('without the Agent permission and without routines nothing is offered', (tester) async {
    await _signIn(const AccountPermissions(routines: true));
    await mount(tester, const RoutinesScreen());
    expect(find.byType(TextField), findsNothing);
    expect(find.text(routineExamples.first.title), findsNothing);
  });

  testWidgets('what a routine reads or writes needs its own permission', (tester) async {
    await _signIn(const AccountPermissions(routines: true, agent: true));
    api.routines = [
      _saved(),
      _saved(more: {'id': 'r2', 'delivery_whatsapp': true, 'whatsapp_target_jid': 'fam@g.us'}),
      _saved(more: {'id': 'r3', 'context_source': {'type': 'insight'}}),
      _saved(more: {'id': 'r4', 'context_source': {'type': 'calendar'}}),
    ];
    await mount(tester, const RoutinesScreen());
    expect(find.text(L10n.t('delete')), findsNWidgets(4));
    expect(find.text(L10n.t('routines_run_now')), findsOneWidget);
    expect(find.text(L10n.t('routines_run_and_send')), findsNothing);
    for (final perm in ['accounts_perm_whatsapp', 'accounts_perm_memory', 'accounts_perm_calendar']) {
      expect(find.text(L10n.t('routines_needs_permission', {'perm': L10n.t(perm)})), findsOneWidget);
    }
    await onAPhone(tester);

    // Each ready-made one looks into the memory or the calendar.
    expect(find.text(L10n.t('routines_examples')), findsNothing);

    await tester.tap(find.text(L10n.t('edit')));
    await tester.pumpAndSettle();
    expect(chip('Telegram'), findsOneWidget);
    expect(chip('WhatsApp'), findsNothing);
  });

  testWidgets('only the ready-made routines an account may run are offered', (tester) async {
    await _signIn(const AccountPermissions(routines: true, agent: true, calendar: true));
    await mount(tester, const RoutinesScreen());
    expect(find.text(L10n.t('routines_example_morning_desc')), findsOneWidget);
    expect(find.text(L10n.t('routines_example_week_desc')), findsNothing);
  });

  testWidgets('a new result is open and seen when the screen is looked at', (tester) async {
    api.routines = [
      _saved(more: {'last_generated_content': 'Two meetings today.', 'notice': 'ready'}),
    ];
    await mount(tester, const RoutinesScreen(), tab: routinesTabIndex);
    await tester.pump();
    expect(find.text('Two meetings today.'), findsOneWidget);
    expect(api.seen, ['r1']);
    await tester.pumpWidget(const SizedBox());
    // Flutter before 3.50 looks for waiting timers before the tear-downs run.
    container.dispose();
  });

  testWidgets('a routine that gave up says so on every screen, once', (tester) async {
    var opened = 0;
    api.notices = [
      _saved(more: {
        'notice': 'failed',
        'last_error': 'No model is loaded.',
        'last_attempt_at': '2026-12-23T09:20:00Z',
      }),
    ];
    await mount(
      tester,
      Stack(
        children: [
          NoticeStack(children: [RoutineNoticeCard(onOpenRoutines: () => opened++)]),
        ],
      ),
    );
    await tester.pump();
    final title = L10n.t('routines_notice_failed', {'prompt': 'Morning plan'});
    expect(find.text(title), findsOneWidget);
    expect(find.text('No model is loaded.'), findsOneWidget);
    expect(alert.raised, [title]);

    await tester.tap(find.text(L10n.t('routines_open')));
    await tester.pump();
    await tester.pump();
    expect(opened, 1);
    expect(api.seen, ['r1']);
    expect(find.text(title), findsNothing);
    expect(alert.raised, hasLength(1));
    await tester.pumpWidget(const SizedBox());
    // Flutter before 3.50 looks for waiting timers before the tear-downs run.
    container.dispose();
  });
}
