// Match the app's supported SDK; newer CI Flutter deprecates this import.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/engine_install.dart';
import 'package:memo_flutter/models/gpu_info.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/models_provider.dart';
import 'package:memo_flutter/providers/provider_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/llama_installer_view.dart';
import 'package:shared_preferences/shared_preferences.dart';

class _Api extends MemoApiClient {
  _Api(this.script) : super(baseUrl: 'http://fixture.invalid');

  /// Answers of the status route, the last one repeats.
  final List<EngineInstallStatus> script;
  int started = 0;
  bool installed = false;

  @override
  Future<bool> checkLlamaInstallation() async => installed;

  @override
  Future<void> installLlamaServer() async => started++;

  @override
  Future<EngineInstallStatus> getEngineInstallStatus() async {
    final status = script.length > 1 ? script.removeAt(0) : script.first;
    if (!status.running && status.error.isEmpty) installed = true;
    return status;
  }
}

class _Active extends ActiveProviderNotifier {
  _Active(this.name);
  final String name;
  @override
  Future<String> build() async => name;
}

void main() {
  setUp(() => L10n.setLocale(MemoLocale.en));

  Future<SharedPreferences> pump(
    WidgetTester tester,
    _Api api, {
    String provider = '',
    Map<String, Object> saved = const {},
    Size size = const Size(1200, 900),
  }) async {
    tester.view.physicalSize = size;
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues({
      'memo_setup_complete': true,
      ...saved,
    });
    final prefs = await SharedPreferences.getInstance();
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          prefsProvider.overrideWithValue(prefs),
          apiClientProvider.overrideWithValue(api),
          setupCompleteProvider.overrideWith(
            (ref) =>
                SetupCompleteNotifier(ref, prefs, confirmWithBackend: false),
          ),
          activeProviderTypeProvider.overrideWith(() => _Active(provider)),
          gpuInfoProvider.overrideWith((ref) async => const GPUInfo()),
        ],
        child: const MaterialApp(home: Scaffold(body: LlamaInstallerOverlay())),
      ),
    );
    await tester.pumpAndSettle();
    return prefs;
  }

  final title = find.byKey(const Key('engine_not_now'));

  testWidgets('without a graphics card there is a way out, and it is remembered', (
    tester,
  ) async {
    final prefs = await pump(
      tester,
      _Api([const EngineInstallStatus()]),
      size: const Size(360, 640),
    );
    expect(tester.takeException(), isNull);
    expect(title, findsOneWidget);
    await tester.ensureVisible(title);
    await tester.tap(title);
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('llama_missing_title')), findsNothing);
    expect(prefs.getBool('engine_prompt_dismissed'), isTrue);
    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('who chats through a provider is not asked', (tester) async {
    await pump(
      tester,
      _Api([const EngineInstallStatus()]),
      provider: 'Subscriptions',
    );
    expect(find.text(L10n.t('llama_missing_title')), findsNothing);
    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('the installation shows how far it is and closes the prompt', (
    tester,
  ) async {
    final api = _Api([
      const EngineInstallStatus(running: true, step: 'download', percent: 40),
      const EngineInstallStatus(),
    ]);
    await pump(tester, api);
    await tester.tap(find.byKey(const Key('engine_install')));
    await tester.pump();
    await tester.pump();
    expect(api.started, 1);
    expect(
      find.text(L10n.t('engine_step_download', {'percent': '40'})),
      findsOneWidget,
    );
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('llama_missing_title')), findsNothing);
    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('a failed installation says why and can be tried again', (
    tester,
  ) async {
    await pump(
      tester,
      _Api([const EngineInstallStatus(error: 'No internet.')]),
    );
    await tester.tap(find.byKey(const Key('engine_install')));
    await tester.pumpAndSettle();
    expect(find.text('No internet.'), findsOneWidget);
    expect(find.text(L10n.t('retry')), findsOneWidget);
    await tester.pumpWidget(const SizedBox.shrink());
  });
}
