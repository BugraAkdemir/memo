import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/top_messenger.dart';
import 'package:memo_flutter/models/browser_install_progress.dart';
import 'package:memo_flutter/models/gpu_info.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/models_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/settings_dialog.dart';

/// A switch in Settings that failed jumped back, and the message explaining it
/// lay behind the window. The same overrides as settings_dialog_test.dart keep
/// the dialog off the network.
void main() {
  testWidgets('an app-wide message appears inside the open Settings window',
      (tester) async {
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    tester.view.physicalSize = const Size(1200, 800);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);

    late BuildContext appContext;
    late StateSetter rebuild;
    var settingsOpen = true;
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          prefsProvider.overrideWithValue(prefs),
          apiClientProvider.overrideWithValue(
            MemoApiClient(baseUrl: 'http://127.0.0.1:1'),
          ),
          embeddingStatusProvider.overrideWith(
            (ref) => Stream.value(const ServerStatus()),
          ),
          authGateProvider.overrideWith(
            (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
          ),
          browserInstallProgressProvider.overrideWith(
            (ref) => Stream.value(const BrowserInstallProgress()),
          ),
        ],
        child: MaterialApp(
          home: Scaffold(
            body: StatefulBuilder(
              builder: (context, setState) {
                appContext = context;
                rebuild = setState;
                return settingsOpen ? const SettingsDialog() : const SizedBox();
              },
            ),
          ),
        ),
      ),
    );
    await tester.pump();

    TopMessenger.of(appContext).showSnackBar(
      const SnackBar(content: Text('first message')),
    );
    await tester.pump();
    expect(
      find.descendant(
        of: find.byType(SettingsDialog),
        matching: find.text('first message'),
      ),
      findsOneWidget,
    );

    // With Settings closed the app's own messenger is used again.
    rebuild(() => settingsOpen = false);
    await tester.pump();
    TopMessenger.of(appContext).showSnackBar(
      const SnackBar(content: Text('second message')),
    );
    await tester.pump();
    expect(find.text('second message'), findsOneWidget);
    // Let both snack bars run out, so no timer outlives the test.
    await tester.pump(const Duration(seconds: 5));
    await tester.pump(const Duration(seconds: 1));
  });
}
