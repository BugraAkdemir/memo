import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/browser_install_progress.dart';
import 'package:memo_flutter/models/gpu_info.dart';
import 'package:memo_flutter/providers/agent_provider.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/models_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/settings_dialog.dart';

// Regression coverage for the v3.3.4 Settings redesign: 20 flat, identically
// weighted tabs became a searchable rail grouped under a handful of eyebrow
// headers. These tests cover the two things that redesign could plausibly
// break: the search filter actually narrowing/restoring the list, and the
// dialog's own layout staying overflow-free once the window gets small
// (the user explicitly flagged this as a risk to watch for).
final _railList = find.byKey(const Key('settingsRailList'));
final _railScrollable = find.descendant(of: _railList, matching: find.byType(Scrollable));

Future<void> _pumpSettingsDialog(
  WidgetTester tester, {
  Size size = const Size(1200, 800),
  Map<String, Object> initialPrefs = const {},
  List<Override> overrides = const [],
}) async {
  SharedPreferences.setMockInitialValues(initialPrefs);
  final prefs = await SharedPreferences.getInstance();
  L10n.setLocale(MemoLocale.tr);

  // MaterialApp/WidgetsApp derives its own MediaQuery from the test
  // binding's FlutterView rather than an ancestor MediaQuery override, so
  // wrapping the tree in one (as this helper used to) is silently a no-op —
  // the dialog always saw the default 800x600 test surface regardless of
  // `size`. Found while adding the phone-width tests below: the "shrinks to
  // a small size" test never actually shrank anything. This is the same
  // tester.view approach every other screen test in this suite already uses.
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.reset);

  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        prefsProvider.overrideWithValue(prefs),
        // Port 1 is a privileged port nothing listens on in a test sandbox —
        // connecting fails fast and reliably, no mocking library needed.
        apiClientProvider.overrideWithValue(MemoApiClient(baseUrl: 'http://127.0.0.1:1')),
        // The active tab (GeneralTab) watches this — the real provider
        // polls every 30s via Future.delayed, which flutter_test flags as
        // a leaked pending timer once the test ends. A single fixed value
        // is all this suite needs.
        embeddingStatusProvider.overrideWith((ref) => Stream.value(const ServerStatus())),
        // Several settings_provider.dart providers gate themselves on
        // authGateBlocked(ref.read(authGateProvider)) — a real (unmocked)
        // instantiation of that StreamProvider makes a genuine network
        // call via the unreachable 127.0.0.1:1 client and leaves a pending
        // Dio/retry timer behind once the test tears down. Only actually
        // observed once a test sets initialPrefs with a saved session role
        // (the permission-gating tests below) — overridden unconditionally
        // here so every test in this file stays isolated from real sockets.
        authGateProvider.overrideWith(
            (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
        // Same reasoning as embeddingStatusProvider above — GeneralTab's
        // browser-engine section watches this real polling StreamProvider
        // too.
        browserInstallProgressProvider.overrideWith(
            (ref) => Stream.value(const BrowserInstallProgress())),
        ...overrides,
      ],
      child: const MaterialApp(home: Scaffold(body: SettingsDialog())),
    ),
  );
  await tester.pump();
}

// Rail labels are read through L10n rather than hardcoded, so these tests
// assert the real UI in whatever the active locale is instead of breaking
// the moment the default language changes (it flipped to English on
// 2026-08-13).
String get _providersGroup => L10n.t('settings_group_providers');
String get _agentsGroup => L10n.t('settings_group_agents');
String get _systemGroup => L10n.t('settings_group_system');
String get _reportBugTab => L10n.t('tab_report_bug');

/// A search term guaranteed to match the Report Bug row and nothing in the
/// Providers or Agents groups: the first word of that row's own label
/// ("report" / "hata").
String get _reportBugTerm => _reportBugTab.split(' ').first.toLowerCase();

void main() {
  testWidgets('shows grouped headers and tab rows with no layout overflow at a normal window size',
      (tester) async {
    await _pumpSettingsDialog(tester);

    expect(find.text(_providersGroup), findsOneWidget);
    await tester.scrollUntilVisible(find.text(_agentsGroup), 150, scrollable: _railScrollable);
    expect(find.text(_agentsGroup), findsOneWidget);
    await tester.scrollUntilVisible(find.text(_reportBugTab), 150, scrollable: _railScrollable);
    expect(find.text(_reportBugTab), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('stays overflow-free when the window shrinks to a small size', (tester) async {
    await _pumpSettingsDialog(tester, size: const Size(360, 640));
    await tester.pump(const Duration(milliseconds: 50));

    // The redesign fixes the dialog's own pixel size once from the
    // viewport rather than letting inner Row/Column widgets assume more
    // space than they're given — this is the regression this test guards:
    // a shrinking host window must never throw a RenderFlex overflow from
    // the settings sidebar or its search field.
    expect(tester.takeException(), isNull);
  });

  testWidgets('search narrows the rail to matching rows and hides now-empty groups', (tester) async {
    await _pumpSettingsDialog(tester);

    await tester.enterText(find.byType(TextField), _reportBugTerm);
    await tester.pump();

    expect(find.text(_reportBugTab), findsOneWidget);
    // No item in the "Agents & Automation" group matches the term — the
    // whole group, header included, must disappear rather than show an
    // empty section.
    expect(find.text(_agentsGroup), findsNothing);
    expect(find.text(_providersGroup), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('shows a no-results message when nothing matches the search', (tester) async {
    await _pumpSettingsDialog(tester);

    await tester.enterText(find.byType(TextField), 'zzz-nomatch-zzz');
    await tester.pump();

    expect(find.text(L10n.t('settings_search_no_results')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('clearing the search restores every group', (tester) async {
    await _pumpSettingsDialog(tester);

    await tester.enterText(find.byType(TextField), _reportBugTerm);
    await tester.pump();
    expect(find.text(_providersGroup), findsNothing);

    await tester.enterText(find.byType(TextField), '');
    await tester.pump();

    expect(find.text(_providersGroup), findsOneWidget);
    await tester.scrollUntilVisible(find.text(_systemGroup), 150, scrollable: _railScrollable);
    expect(find.text(_systemGroup), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('search looks inside the pages, says why and opens the right section',
      (tester) async {
    await _pumpSettingsDialog(tester); // Turkish
    await tester.enterText(find.byType(TextField), 'bellek');
    await tester.pump();
    expect(
      find.descendant(of: _railList, matching: find.text(L10n.t('memory'))),
      findsOneWidget,
      reason: 'the page is called Hafıza; up to 5.2 it was Bellek',
    );

    await tester.enterText(find.byType(TextField), L10n.t('agent_mode_section'));
    await tester.pump();
    final hit = find.descendant(
      of: _railList,
      matching: find.text(
        L10n.t('settings_search_match', {'what': L10n.t('agent_mode_section')}),
      ),
    );
    expect(hit, findsOneWidget);
    await tester.tap(hit);
    await tester.pump();
    expect(find.text(L10n.t('memory_section')), findsOneWidget,
        reason: 'the Features section is open, not the first one');
    expect(tester.takeException(), isNull);
    // What the opened page asks the backend gets its answer.
    await tester.pump(const Duration(milliseconds: 100));
    await tester.pump(const Duration(milliseconds: 100));
  });

  // The "stays overflow-free" test above only asserts no RenderFlex
  // assertion fired, which doesn't distinguish this bug from correct
  // behavior — Scaffold silently clips an oversized Dialog child rather
  // than throwing, so nothing in that test's own signal changes. Reported
  // live: dialogWidth's lower bound (400.0) was applied unconditionally, so
  // on a 375px phone the dialog asked for 400px inside a viewport that
  // (after insetPadding) only had ~295px — the fixed-width 216px rail and
  // the tab content next to it were squeezed into whatever the clip left,
  // with most of both genuinely unreachable rather than just cramped.
  testWidgets(
      'at phone width the rail moves into a drawer instead of squeezing '
      'the tab content', (tester) async {
    await _pumpSettingsDialog(tester, size: const Size(375, 812));
    await tester.pump(const Duration(milliseconds: 50));

    // The rail's own content (e.g. the search field) is not laid out
    // inline at all — only reachable through the drawer.
    expect(find.byKey(const Key('settingsRailList')), findsNothing);
    expect(find.byIcon(Icons.menu), findsOneWidget);

    await tester.tap(find.byIcon(Icons.menu));
    await tester.pump(const Duration(milliseconds: 300));

    expect(find.byKey(const Key('settingsRailList')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  // Faz 5.1.1 (yapacam.md): a "user"-role account with a permission box
  // unchecked never even sees the corresponding Settings tab — the actual
  // client-side gate on top of the backend's own requirePermission checks.
  testWidgets(
      'a restricted user session hides the Providers tab but keeps General',
      (tester) async {
    await _pumpSettingsDialog(tester, initialPrefs: {
      'memo_session_role': 'user',
      'memo_session_permissions': '{"models":false}',
    });

    expect(find.text(L10n.t('tab_providers')), findsNothing);
    // findsWidgets, not findsOneWidget: "General" is both the tab row's own
    // label and (in English) the group header text above it — this only
    // needs to confirm the row/section is still there at all, not count it.
    expect(
      find.descendant(of: _railList, matching: find.text(L10n.t('general'))),
      findsWidgets,
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets(
      'an admin session (or no session at all) always sees every tab',
      (tester) async {
    await _pumpSettingsDialog(tester, initialPrefs: {
      'memo_session_role': 'admin',
      'memo_session_permissions': '{"models":false,"memory":false}',
    });

    expect(
      find.descendant(
          of: _railList, matching: find.text(L10n.t('tab_providers'))),
      findsOneWidget,
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('mail autonomy has its own searchable owner settings tab', (tester) async {
    await _pumpSettingsDialog(tester);
    await tester.enterText(find.byType(TextField), L10n.t('mail_autonomy_tab'));
    await tester.pump();
    expect(find.descendant(of: _railList, matching:find.text(L10n.t('mail_autonomy_tab'))), findsOneWidget);
    expect(tester.takeException(), isNull);
  });
  testWidgets('mail reply settings are hidden from non-admin accounts', (tester) async {
    await _pumpSettingsDialog(tester, initialPrefs: {'memo_session_role':'user'});
    await tester.enterText(find.byType(TextField), L10n.t('mail_autonomy_tab'));
    await tester.pump();
    expect(find.descendant(of: _railList, matching:find.text(L10n.t('mail_autonomy_tab'))), findsNothing);
  });

  testWidgets('settings that count for everybody are hidden from an account that may only chat',
      (tester) async {
    await _pumpSettingsDialog(tester, initialPrefs: {
      'memo_session_role': 'user',
      'memo_session_permissions': '{}',
    });
    for (final key in [
      'system_prompt', 'incognito_prompt', 'tab_mood', 'tab_learning',
      'tab_orchestra', 'backup', 'tab_taskloop', 'tab_agent_permissions',
    ]) {
      await tester.enterText(find.byType(TextField), L10n.t(key));
      await tester.pump();
      expect(find.descendant(of: _railList, matching: find.text(L10n.t(key))),
          findsNothing, reason: key);
    }
    expect(tester.takeException(), isNull);
  });

  // Subscriptions replaced the Beta-gated Gemini tab in the same rail slot: it
  // is a stable feature (CLIProxyAPI ships inside the app), so no Beta switch is
  // needed to see it — only the models permission, like Providers.
  testWidgets('the Subscriptions tab is available without any Beta switch',
      (tester) async {
    await _pumpSettingsDialog(tester);
    await tester.scrollUntilVisible(
        find.text(L10n.t('tab_subscriptions')), 150,
        scrollable: _railScrollable);
    expect(find.text(L10n.t('tab_subscriptions')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('a session without the models permission does not see Subscriptions',
      (tester) async {
    await _pumpSettingsDialog(tester, initialPrefs: {
      'memo_session_role': 'user',
      'memo_session_permissions': '{"models":false}',
    });
    expect(find.text(L10n.t('tab_subscriptions')), findsNothing);
    expect(tester.takeException(), isNull);
  });

  // Web chat is a Beta feature: with Beta off it has no row at all (absent, not
  // greyed out), and searching for it finds nothing.
  testWidgets('the Web chat tab does not exist while Beta Features is off',
      (tester) async {
    await _pumpSettingsDialog(tester);
    expect(find.text(L10n.t('tab_web_chat')), findsNothing);
    await tester.scrollUntilVisible(find.text(L10n.t('tab_subscriptions')), 150,
        scrollable: _railScrollable);
    expect(find.text(L10n.t('tab_web_chat')), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('the Web chat tab appears once Beta Features is on', (tester) async {
    await _pumpSettingsDialog(tester, initialPrefs: {'memo_beta_features': true});
    await tester.scrollUntilVisible(find.text(L10n.t('tab_web_chat')), 150,
        scrollable: _railScrollable);
    expect(find.text(L10n.t('tab_web_chat')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  // The rail's labels, icons and `_buildTabContent` cases are parallel lists
  // that must stay index-aligned. Once, an inserted tab shifted the labels but
  // not the content, so the rail said one thing and opened another. Guard the
  // two neighbours of the Subscriptions slot: each opens its OWN content.
  testWidgets('the tabs around Subscriptions open their own content',
      (tester) async {
    await _pumpSettingsDialog(tester);
    await tester.scrollUntilVisible(
        find.text(L10n.t('tab_subscriptions')), 150,
        scrollable: _railScrollable);
    await tester.tap(find.text(L10n.t('tab_subscriptions')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('subs_desc')), findsOneWidget,
        reason: 'the Subscriptions row did not open the Subscriptions screen');

    await tester.scrollUntilVisible(
        find.text(L10n.t('code_submode_prompts_tab_title')), 150,
        scrollable: _railScrollable);
    await tester.tap(find.text(L10n.t('code_submode_prompts_tab_title')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('subs_desc')), findsNothing,
        reason: 'Code Mode Prompts opened the Subscriptions screen');
    expect(tester.takeException(), isNull);
  });
  testWidgets('decision settings no longer have a separate rail entry', (tester) async {
    await _pumpSettingsDialog(tester);
    expect(find.text(L10n.t('decision_tab_title')), findsNothing);
  });

  testWidgets('General Features exposes Agent Mode and Web Search toggles defaulted on',
      (tester) async {
    await _pumpSettingsDialog(tester);
    await tester.tap(find.text(L10n.t('general_tab_features')));
    await tester.pumpAndSettle();

    final featuresList = find.byType(ListView).last;
    await tester.scrollUntilVisible(
      find.text(L10n.t('web_search_section')),
      200,
      scrollable: find.descendant(of: featuresList, matching: find.byType(Scrollable)),
    );
    expect(find.text(L10n.t('agent_mode_section')), findsOneWidget);
    expect(find.text(L10n.t('agent_mode_active')), findsOneWidget);
    expect(find.text(L10n.t('web_search_section')), findsOneWidget);
    expect(find.text(L10n.t('web_search_on')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('General Features shows how long an agent answer may take', (tester) async {
    await _pumpSettingsDialog(
      tester,
      overrides: [agentTurnLimitProvider.overrideWith((ref) async => 45)],
    );
    await tester.tap(find.text(L10n.t('general_tab_features')));
    await tester.pumpAndSettle();
    await tester.scrollUntilVisible(
      find.text(L10n.t('agent_turn_limit_desc')),
      200,
      scrollable: find.descendant(
        of: find.byType(ListView).last,
        matching: find.byType(Scrollable),
      ),
    );
    // A value that is not in the list of choices (set by hand) still shows.
    expect(find.text(L10n.t('agent_turn_limit_minutes', {'n': '45'})), findsWidgets);
    expect(tester.takeException(), isNull);
  });

  testWidgets('rail exposes prompts and channels groups and opens updated About tab',
      (tester) async {
    await _pumpSettingsDialog(tester);

    expect(
      find.descendant(
        of: _railList,
        matching: find.text(L10n.t('settings_group_general')),
      ),
      findsWidgets,
    );

    for (final key in [
      'settings_group_providers',
      'settings_group_prompts',
      'settings_group_memory',
      'settings_group_agents',
      'settings_group_channels',
      'settings_group_system',
      'settings_group_other',
    ]) {
      final header = find.descendant(of: _railList, matching: find.text(L10n.t(key)));
      await tester.scrollUntilVisible(
        header,
        150,
        scrollable: _railScrollable,
      );
      expect(header, findsOneWidget);
    }

    final aboutRow = find.descendant(of: _railList, matching: find.text(L10n.t('about')));
    await tester.scrollUntilVisible(
      aboutRow,
      150,
      scrollable: _railScrollable,
    );
    await tester.tap(aboutRow);
    await tester.pump();

    expect(find.text(L10n.t('about_vision_body')), findsOneWidget);
    final aboutScrollable = find.descendant(
      of: find.byType(ListView).last,
      matching: find.byType(Scrollable),
    );
    await tester.scrollUntilVisible(
      find.text(L10n.t('about_tech_body')),
      150,
      scrollable: aboutScrollable,
    );
    expect(find.text(L10n.t('about_tech_body')), findsOneWidget);
    expect(L10n.t('about_tech_body'), contains('Go 1.26'));
    expect(L10n.t('about_tech_body'), contains('FTS5'));
    expect(L10n.t('about_license'), contains('AGPL-3.0'));
    expect(tester.takeException(), isNull);
  });

}
