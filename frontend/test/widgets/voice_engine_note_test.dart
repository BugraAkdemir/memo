import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/live_mode_config.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/providers/skill_provider.dart';
import 'package:memo_flutter/providers/voice_mode_provider.dart';
import 'package:memo_flutter/widgets/chat_input.dart';
import 'package:memo_flutter/widgets/settings/tabs/live_mode_tab.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../support/fake_skills.dart';

class _Unauthorized implements HttpClientAdapter {
  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async =>
      ResponseBody.fromString(
        '{"error":"unauthorized"}',
        401,
        headers: {
          Headers.contentTypeHeader: [Headers.jsonContentType],
        },
      );

  @override
  void close({bool force = false}) {}
}

class _Voice extends VoiceModeNotifier {
  _Voice(super.ref);
  int toggles = 0;

  @override
  Future<void> toggle() async => toggles++;
}

// flutter_test runs widget tests as Android, where the engines that stream both
// ways have no way to be heard.
void main() {
  late _Voice voice;
  final note = L10n.t('live_mode_not_here', {'engine': L10n.t('live_mode_engine_google_live')});

  Future<void> mount(WidgetTester tester, Widget child, {String engine = 'google_live'}) async {
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = _Unauthorized();
    tester.view.physicalSize = const Size(1000, 1000);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          apiClientProvider.overrideWithValue(client),
          prefsProvider.overrideWithValue(prefs),
          authGateProvider.overrideWith(
            (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
          ),
          skillListProvider.overrideWith(FakeSkillList.new),
          liveModeConfigProvider.overrideWith(
            (ref) async => LiveModeConfig(enabled: true, activeEngine: engine),
          ),
          voiceModeProvider.overrideWith((ref) => voice = _Voice(ref)),
        ],
        child: MaterialApp(home: Scaffold(body: child)),
      ),
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
  }

  testWidgets('the settings say that the engine does not run here', (tester) async {
    await mount(tester, const LiveModeTab());
    expect(find.text(note), findsOneWidget);
  });

  testWidgets('no note for an engine that does', (tester) async {
    await mount(tester, const LiveModeTab(), engine: 'local');
    expect(find.text(note), findsNothing);
  });

  testWidgets('starting voice chat says once what is used instead', (tester) async {
    await mount(
      tester,
      const Column(mainAxisAlignment: MainAxisAlignment.end, children: [ChatInput()]),
    );
    final button = find.byTooltip(L10n.t('voice_mode_start'));
    await tester.tap(button);
    await tester.pump(const Duration(seconds: 1));
    expect(find.text(note), findsOneWidget);
    expect(voice.toggles, 1);

    for (var i = 0; i < 20; i++) {
      await tester.pump(const Duration(seconds: 1));
    }
    expect(find.text(note), findsNothing);
    await tester.tap(button);
    await tester.pump(const Duration(seconds: 1));
    expect(voice.toggles, 2);
    expect(find.text(note), findsNothing);
  });
}
