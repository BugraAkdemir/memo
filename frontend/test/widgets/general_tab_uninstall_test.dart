import 'package:flutter/material.dart';
import 'package:flutter/foundation.dart' show TargetPlatform;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/settings/settings_search.dart';
import 'package:memo_flutter/widgets/settings/tabs/general_tab.dart';

void main() {
  Future<void> pump(WidgetTester tester, String backendUrl) async {
    L10n.setLocale(MemoLocale.en);
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    tester.view.physicalSize = const Size(1000, 1600);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(ProviderScope(
      overrides: [
        prefsProvider.overrideWithValue(prefs),
        apiClientProvider.overrideWithValue(MemoApiClient(baseUrl: backendUrl)),
      ],
      child: const MaterialApp(
        home: Scaffold(body: GeneralTab(initialSection: GeneralSection.cli)),
      ),
    ));
    await tester.pump();
  }

  final uninstallRow = find.byIcon(Icons.delete_forever);

  // Pressing Uninstall in a window onto the home server used to delete Memo and
  // all data there.
  testWidgets('a desktop app connected to another computer offers no uninstall',
      (tester) async {
    await pump(tester, 'http://192.168.1.50:8090');
    expect(uninstallRow, findsNothing);
    expect(find.text(L10n.t('cli_reinstall_title')), findsNothing);
    expect(
      find.text(L10n.t('uninstall_client_only_note', {'host': '192.168.1.50'})),
      findsOneWidget,
    );
  }, variant: TargetPlatformVariant.only(TargetPlatform.linux));

  testWidgets('the app on Memo\'s own computer keeps it', (tester) async {
    await pump(tester, 'http://127.0.0.1:8090');
    expect(uninstallRow, findsOneWidget);
    expect(find.text(L10n.t('cli_reinstall_title')), findsOneWidget);
    expect(find.text(L10n.t('cli_windows_note')), findsNothing);
  }, variant: TargetPlatformVariant.only(TargetPlatform.linux));

  testWidgets('the note about memo.exe is for Windows', (tester) async {
    await pump(tester, 'http://127.0.0.1:8090');
    expect(find.text(L10n.t('cli_windows_note')), findsOneWidget);
    expect(uninstallRow, findsOneWidget);
  }, variant: TargetPlatformVariant.only(TargetPlatform.windows));

  testWidgets('a phone has no terminal and uninstall section', (tester) async {
    await pump(tester, 'http://192.168.1.50:8090');
    expect(find.text(L10n.t('general_tab_cli')), findsNothing);
    expect(uninstallRow, findsNothing);
  }, variant: TargetPlatformVariant.only(TargetPlatform.android));
}
