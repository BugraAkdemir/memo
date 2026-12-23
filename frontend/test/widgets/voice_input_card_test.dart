// Match the app's supported SDK; newer CI Flutter deprecates this import.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/friendly_error.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/voice_input.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/settings/voice_input_card.dart';

/// Answers from a script, the last entry repeats.
class _Api extends MemoApiClient {
  _Api(this.script) : super(baseUrl: 'http://fixture.invalid');
  final List<VoiceInputStatus> script;
  final switched = <bool>[];
  WordedException? refusal;

  @override
  Future<VoiceInputStatus> getVoiceInputStatus() async =>
      script.length > 1 ? script.removeAt(0) : script.first;

  @override
  Future<void> setWhisperEnabled(bool enabled) async {
    switched.add(enabled);
    if (refusal != null) throw refusal!;
  }
}

void main() {
  setUp(() => L10n.setLocale(MemoLocale.en));

  Future<ProviderContainer> pump(WidgetTester tester, _Api api) async {
    final container = ProviderContainer(
      overrides: [
        apiClientProvider.overrideWithValue(api),
        authGateProvider.overrideWith(
          (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
        ),
      ],
    );
    addTearDown(container.dispose);
    container.listen(authGateProvider, (_, _) {});
    await container.read(authGateProvider.future);
    await tester.pumpWidget(
      UncontrolledProviderScope(
        container: container,
        child: const MaterialApp(home: Scaffold(body: VoiceInputCard())),
      ),
    );
    await tester.pumpAndSettle();
    return container;
  }

  bool switchIsOn(WidgetTester tester) =>
      tester.widget<Switch>(find.byType(Switch)).value;

  testWidgets('the first switch-on says what it downloads and shows how far it is', (
    tester,
  ) async {
    const off = VoiceInputStatus(toDownload: 487601967);
    final api = _Api([
      off,
      const VoiceInputStatus(state: 'downloading', percent: 40, total: 100),
      const VoiceInputStatus(state: 'ready', enabled: true),
    ]);
    final container = await pump(tester, api);
    expect(
      find.text(L10n.t('whisper_needs_download', {'size': '488 MB'})),
      findsOneWidget,
    );

    await tester.tap(find.byType(Switch));
    await tester.pump();
    await tester.pump();
    expect(api.switched, [true]);
    expect(
      find.text(L10n.t('whisper_downloading', {'percent': '40'})),
      findsOneWidget,
    );
    expect(switchIsOn(tester), isTrue);
    // Not on yet: the microphone would record for nothing.
    expect(container.read(whisperEnabledProvider).value, isFalse);

    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('whisper_active')), findsOneWidget);
    expect(container.read(whisperEnabledProvider).value, isTrue);
    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('a refused switch stays off and the reason is said', (
    tester,
  ) async {
    final api = _Api([const VoiceInputStatus(state: 'engine_missing')])
      ..refusal = const WordedException('No speech engine here.');
    final container = await pump(tester, api);
    expect(find.text(L10n.t('whisper_engine_missing')), findsOneWidget);
    await tester.tap(find.byType(Switch));
    await tester.pumpAndSettle();
    expect(switchIsOn(tester), isFalse);
    expect(
      container.read(errorMessageProvider),
      contains('No speech engine here.'),
    );
    await tester.pumpWidget(const SizedBox.shrink());
  });
}
