import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/core/system_install.dart';
import 'package:memo_flutter/core/theme.dart';
import 'package:memo_flutter/models/gpu_info.dart';
import 'package:memo_flutter/models/local_model.dart';
import 'package:memo_flutter/models/orchestra_config.dart';
import 'package:memo_flutter/models/provider_config.dart';
import 'package:memo_flutter/providers/agent_provider.dart';
import 'package:memo_flutter/providers/models_provider.dart';
import 'package:memo_flutter/providers/mood_provider.dart';
import 'package:memo_flutter/providers/orchestra_provider.dart';
import 'package:memo_flutter/providers/provider_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/engine_strip.dart';

// Fake AsyncNotifiers that skip the real network call in build() — each
// mirrors the provider it replaces so EngineStrip's ref.watch calls resolve
// to a fixed value instead of hitting apiClientProvider (unconfigured in
// tests) and falling back to an AsyncError.
class _FakeMemoryEnabled extends MemoryEnabledNotifier {
  final bool value;
  _FakeMemoryEnabled(this.value);
  @override
  Future<bool> build() async => value;
}

class _FakeLocalModels extends LocalModelsNotifier {
  final List<LocalModel> value;
  _FakeLocalModels(this.value);
  @override
  Future<List<LocalModel>> build() async => value;
}

class _FakeActiveProvider extends ActiveProviderNotifier {
  @override
  Future<String> build() async => '';
}

class _FakeOrchestraConfig extends OrchestraConfigNotifier {
  @override
  Future<OrchestraConfig> build() async => const OrchestraConfig();
}

class _AutoApproveOn extends AgentAutoPermissionNotifier {
  _AutoApproveOn(super.ref) {
    state = true;
  }
  final saved = <bool>[];
  @override
  Future<void> setEnabled(bool enabled) async {
    saved.add(enabled);
    state = enabled;
  }
}

LocalModel _embeddingModel() => LocalModel.fromJson({
      'repo_id': 'nomic-ai/nomic-embed-text-v1.5-GGUF',
      'filename': 'nomic-embed-text-v1.5.Q4_K_M.gguf',
      'size': 84106624,
      'path': 'data/models/nomic-embed-text-v1.5.Q4_K_M.gguf',
      'is_embedding': true,
    });

/// Pumps EngineStrip at a desktop-realistic width, matching how the strip
/// actually gets used (Memo's app window is always considerably wider than
/// this in practice) so the existing pixel-position assertions below stay
/// meaningful. The indicator row used to overflow below its own natural
/// content width regardless of surface size (fixed 2026-08-16 — see
/// "scrolls instead of overflowing" below) — that's no longer a factor in
/// picking this width.
Future<void> _pumpEngineStrip(
  WidgetTester tester, {
  required List<Override> overrides,
  VoidCallback? onOpenModels,
}) async {
  tester.view.physicalSize = const Size(1400, 800);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);

  await tester.pumpWidget(
    ProviderScope(
      overrides: overrides,
      child: MaterialApp(
        home: Scaffold(
          body: EngineStrip(onOpenModels: onOpenModels ?? () {}),
        ),
      ),
    ),
  );
}

/// Same as [_pumpEngineStrip] but at a phone-width surface (375px) — used
/// only by the narrow-width regression test below, which needs an actually
/// narrow viewport rather than the desktop-realistic default above.
Future<void> _pumpEngineStripNarrow(
  WidgetTester tester, {
  required List<Override> overrides,
}) async {
  tester.view.physicalSize = const Size(375, 800);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);

  await tester.pumpWidget(
    ProviderScope(
      overrides: overrides,
      child: const MaterialApp(
        home: Scaffold(body: EngineStrip(onOpenModels: _noop)),
      ),
    ),
  );
}

void _noop() {}

void main() {
  // Baseline overrides shared by every case — only the ones a test cares
  // about get replaced, so each test stays focused on what it's checking.
  List<Override> baseline({
    ServerStatus chat = const ServerStatus(),
    ServerStatus embedding = const ServerStatus(),
    List<DownloadProgress> downloads = const [],
    bool memoryEnabled = false,
    List<LocalModel> localModels = const [],
  }) {
    return [
      modelStatusProvider.overrideWith((ref) => Stream.value(chat)),
      embeddingStatusProvider.overrideWith((ref) => Stream.value(embedding)),
      downloadProgressProvider.overrideWith((ref) => Stream.value(downloads)),
      moodEnabledProvider.overrideWith((ref) => Stream.value(false)),
      memoryEnabledProvider.overrideWith(() => _FakeMemoryEnabled(memoryEnabled)),
      localModelsProvider.overrideWith(() => _FakeLocalModels(localModels)),
      activeProviderTypeProvider.overrideWith(() => _FakeActiveProvider()),
      orchestraConfigProvider.overrideWith(() => _FakeOrchestraConfig()),
      // agentAutoPermissionProvider is intentionally left un-overridden: its
      // real notifier always attempts one API read from its constructor
      // regardless of subclassing, but swallows the failure and stays at its
      // default `false` — which is exactly what every case here wants.
    ];
  }

  testWidgets('shows the offline hint when nothing is running', (tester) async {
    await _pumpEngineStrip(tester, overrides: baseline());
    await tester.pumpAndSettle();

    expect(find.text(L10n.t('engine_no_model')), findsOneWidget);
    expect(find.text(L10n.t('engine_memory_missing')), findsNothing);
  });

  testWidgets('an account that may not open the model page is not sent there', (tester) async {
    await tester.pumpWidget(
      ProviderScope(
        overrides: baseline(memoryEnabled: true),
        child: const MaterialApp(home: Scaffold(body: EngineStrip(onOpenModels: null))),
      ),
    );
    await tester.pumpAndSettle();
    // What is the case is still said, what it cannot do is not offered.
    expect(find.text(L10n.t('engine_no_model')), findsOneWidget);
    expect(find.text(L10n.t('engine_memory_missing')), findsOneWidget);
    expect(find.text(L10n.t('engine_open_models')), findsNothing);
    expect(find.textContaining(L10n.t('engine_start_model')), findsNothing);
    expect(find.textContaining(L10n.t('engine_memory_missing_action')), findsNothing);
    await tester.tap(find.text(L10n.t('engine_no_model')));
    expect(tester.takeException(), isNull);
  });

  testWidgets('auto-approve is shown while it is on, and a tap turns it off', (tester) async {
    late _AutoApproveOn auto;
    await _pumpEngineStrip(tester, overrides: [
      ...baseline(),
      agentAutoPermissionProvider.overrideWith((ref) => auto = _AutoApproveOn(ref)),
    ]);
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('auto_permission_short')));
    await tester.pumpAndSettle();
    expect(auto.saved, [false]);
    expect(find.text(L10n.t('auto_permission_short')), findsNothing);
  });

  testWidgets('shows the chat model filename when a local model is running',
      (tester) async {
    await _pumpEngineStrip(
      tester,
      overrides: baseline(
        chat: const ServerStatus(running: true, modelPath: '/models/gemma-3-4b.gguf'),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('gemma-3-4b.gguf'), findsOneWidget);
    expect(find.text(L10n.t('engine_no_model')), findsNothing);
  });

  testWidgets('names the provider that answers, and the local model as idle beside it',
      (tester) async {
    await _pumpEngineStrip(
      tester,
      overrides: [
        ...baseline(
          chat: const ServerStatus(running: true, modelPath: '/models/gemma-3-4b.gguf'),
        ),
        activeProviderTypeProvider.overrideWith(() => _StaticActiveProvider('CustomLocal')),
        providerListProvider.overrideWith(
          () => _StaticProviderList(const [
            ProviderConfig(type: 'custom', name: 'CustomLocal', model: 'cloud-model', enabled: true),
          ]),
        ),
      ],
    );
    await tester.pumpAndSettle();

    final cloud = find.text('cloud-model');
    final local = find.text(
      L10n.t('model_loaded_not_answering', {'name': 'gemma-3-4b.gguf'}),
    );
    expect(cloud, findsOneWidget);
    expect(local, findsOneWidget);
    expect(tester.getTopLeft(cloud).dx, lessThan(tester.getTopLeft(local).dx));
    expect(find.text('gemma-3-4b.gguf'), findsNothing);
  });

  testWidgets('shows the model that is being started', (tester) async {
    await _pumpEngineStrip(
      tester,
      overrides: baseline(
        chat: const ServerStatus(starting: 'Qwen3-4B', modelPath: '/models/Qwen3-4B.gguf'),
      ),
    );
    // Not pumpAndSettle: the spinner never settles.
    await tester.pump();
    await tester.pump();

    expect(
      find.text(L10n.t('model_starting_status', {'name': 'Qwen3-4B'})),
      findsOneWidget,
    );
    expect(find.text(L10n.t('engine_no_model')), findsNothing);
  });

  testWidgets('names the model the first message starts', (tester) async {
    await _pumpEngineStrip(
      tester,
      overrides: baseline(chat: const ServerStatus(nextModel: 'Qwen3-4B')),
    );
    await tester.pumpAndSettle();

    expect(find.text('Qwen3-4B'), findsOneWidget);
    expect(find.text('· ${L10n.t('engine_starts_with_message')}'), findsOneWidget);
  });

  testWidgets('shows the embedding model filename when it is running',
      (tester) async {
    await _pumpEngineStrip(
      tester,
      overrides: baseline(
        embedding: const ServerStatus(running: true, modelPath: '/models/nomic.gguf'),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('${L10n.t('engine_memory')}: nomic.gguf'), findsOneWidget);
  });

  testWidgets(
      'warns "no memory model" when memory is on, nothing running, and no '
      'embedding model is installed', (tester) async {
    await _pumpEngineStrip(
      tester,
      overrides: baseline(memoryEnabled: true, localModels: const []),
    );
    await tester.pumpAndSettle();

    expect(find.text(L10n.t('engine_memory_missing')), findsOneWidget);
    expect(find.text(L10n.t('engine_memory_stopped')), findsNothing);
  });

  testWidgets('a system that left the memory model out is not warned about', (tester) async {
    debugPartOfSystem = true;
    addTearDown(() => debugPartOfSystem = null);
    await _pumpEngineStrip(
      tester,
      overrides: baseline(memoryEnabled: true, localModels: const []),
    );
    await tester.pumpAndSettle();

    expect(find.text(L10n.t('engine_memory_missing')), findsNothing);
    final said = tester.widget<Text>(find.text(L10n.t('engine_memory_stopped')));
    expect(said.style!.color, isNot(MemoTheme.warningOrange));
  });

  testWidgets(
      'says that memory searches by keyword only (not "no model") when an '
      'embedding model exists but just isn\'t running', (tester) async {
    await _pumpEngineStrip(
      tester,
      overrides: baseline(memoryEnabled: true, localModels: [_embeddingModel()]),
    );
    await tester.pumpAndSettle();

    expect(find.text(L10n.t('engine_memory_stopped')), findsOneWidget);
    expect(find.text(L10n.t('engine_memory_missing')), findsNothing);
  });

  // Conversations are kept and found by keyword without the memory model. "Memory
  // off" made people write what they did not want to be kept.
  for (final (locale, on) in [
    (MemoLocale.en, 'Memory is on'),
    (MemoLocale.tr, 'Hafıza açık'),
  ]) {
    testWidgets('without its model memory is not called off ($locale)', (tester) async {
      L10n.setLocale(locale);
      addTearDown(() => L10n.setLocale(MemoLocale.en));
      await _pumpEngineStrip(
        tester,
        overrides: baseline(memoryEnabled: true, localModels: [_embeddingModel()]),
      );
      await tester.pumpAndSettle();
      expect(find.textContaining(on), findsOneWidget);
    });
  }

  testWidgets('the stop button of the memory model says that Memo goes on remembering',
      (tester) async {
    await _pumpEngineStrip(
      tester,
      overrides: baseline(
        chat: const ServerStatus(running: true, modelPath: '/models/qwen.gguf'),
        embedding: const ServerStatus(running: true, modelPath: '/models/nomic.gguf'),
        memoryEnabled: true,
      ),
    );
    await tester.pumpAndSettle();
    expect(find.byTooltip(L10n.t('stop_model')), findsOneWidget); // the chat model's
    expect(find.byTooltip(L10n.t('engine_memory_stop_tip')), findsOneWidget);
    expect(L10n.t('engine_memory_stop_tip'), contains('goes on remembering'));
  });

  testWidgets('shows no memory warning when memory is disabled', (tester) async {
    await _pumpEngineStrip(
      tester,
      overrides: baseline(memoryEnabled: false, localModels: const []),
    );
    await tester.pumpAndSettle();

    expect(find.text(L10n.t('engine_memory_missing')), findsNothing);
    expect(find.text(L10n.t('engine_memory_stopped')), findsNothing);
  });

  testWidgets(
      'shows a divider between the offline hint and the memory warning '
      '(regression: they used to render with no gap at all — "Start a "'
      'model●No memory model" stuck together — because the divider only '
      'checked chatRunning/isApiProvider, missing the offline-hint case)',
      (tester) async {
    await _pumpEngineStrip(
      tester,
      overrides: baseline(memoryEnabled: true, localModels: const []),
    );
    await tester.pumpAndSettle();

    // _divider() renders a 1x18 Container; the status dots are 7x7, so this
    // predicate can't accidentally match one of those instead.
    final dividers = find.byWidgetPredicate(
      (w) => w is Container && w.constraints == const BoxConstraints.tightFor(width: 1, height: 18),
    );
    expect(dividers, findsOneWidget);

    final hintRight = tester.getTopRight(find.text('· ${L10n.t('engine_start_model')}')).dx;
    final warningLeft = tester.getTopLeft(find.text(L10n.t('engine_memory_missing'))).dx;
    expect(warningLeft - hintRight, greaterThan(20));
  });

  testWidgets('tapping the memory warning opens the Models tab', (tester) async {
    var tapped = false;
    await _pumpEngineStrip(
      tester,
      overrides: baseline(memoryEnabled: true),
      onOpenModels: () => tapped = true,
    );
    await tester.pumpAndSettle();

    await tester.tap(find.text(L10n.t('engine_memory_missing')));
    await tester.pump();

    expect(tapped, true);
  });

  testWidgets('shows filename and percent for a single active download',
      (tester) async {
    await _pumpEngineStrip(
      tester,
      overrides: baseline(downloads: [
        DownloadProgress.fromJson({
          'active': true,
          'repo_id': 'Qwen/Qwen2.5-7B-Instruct-GGUF',
          'filename': 'qwen2.5-7b.Q4_K_M.gguf',
          'percent': 42.0,
        }),
      ]),
    );
    await tester.pumpAndSettle();

    expect(find.text('qwen2.5-7b.Q4_K_M.gguf'), findsOneWidget);
    expect(find.text('42%'), findsOneWidget);
  });

  testWidgets(
      'collapses several active downloads into "downloading models" with the '
      'averaged percent', (tester) async {
    await _pumpEngineStrip(
      tester,
      overrides: baseline(downloads: [
        DownloadProgress.fromJson({
          'active': true,
          'repo_id': 'a/repo',
          'filename': 'a.gguf',
          'percent': 20.0,
        }),
        DownloadProgress.fromJson({
          'active': true,
          'repo_id': 'b/repo',
          'filename': 'b.gguf',
          'percent': 60.0,
        }),
      ]),
    );
    await tester.pumpAndSettle();

    expect(find.text(L10n.t('engine_downloading_models')), findsOneWidget);
    expect(find.text('40%'), findsOneWidget);
    expect(find.text('a.gguf'), findsNothing);
  });

  testWidgets('ignores a download entry that only carries an error (dismissed, not active)',
      (tester) async {
    await _pumpEngineStrip(
      tester,
      overrides: baseline(downloads: [
        DownloadProgress.fromJson({
          'active': true,
          'repo_id': 'a/repo',
          'filename': 'a.gguf',
          'percent': 10.0,
          'error': 'download request: context canceled',
        }),
      ]),
    );
    await tester.pumpAndSettle();

    // active:true but with an error is a failed/cancelled download, not a
    // live one — the ambient strip should stay quiet about it (the Model
    // Store's banner is where errors are surfaced, not this strip).
    expect(find.text(L10n.t('engine_downloading_models')), findsNothing);
    expect(find.text('a.gguf'), findsNothing);
    expect(find.text(L10n.t('engine_no_model')), findsOneWidget);
  });

  testWidgets(
      'scrolls instead of overflowing when several indicators are active at '
      'a phone-width viewport (regression: the root Row had no scroll/flex '
      'protection and threw a 295px RenderFlex overflow at 375px live)',
      (tester) async {
    await _pumpEngineStripNarrow(
      tester,
      overrides: baseline(
        chat: const ServerStatus(running: true, modelPath: '/models/gemma-3-4b.gguf'),
        memoryEnabled: true,
        downloads: [
          DownloadProgress.fromJson({
            'active': true,
            'repo_id': 'a/repo',
            'filename': 'a.gguf',
            'percent': 10.0,
          }),
        ],
      ),
    );
    await tester.pumpAndSettle();

    expect(tester.takeException(), isNull);
    expect(find.byType(SingleChildScrollView), findsOneWidget);
  });

  testWidgets('shows active API/custom model name and truncates long names without overflow',
      (tester) async {
    await _pumpEngineStrip(
      tester,
      overrides: [
        ...baseline(),
        activeProviderTypeProvider.overrideWith(() => _StaticActiveProvider('CustomLocal')),
        providerListProvider.overrideWith(
          () => _StaticProviderList(const [
            ProviderConfig(
              type: 'custom',
              name: 'CustomLocal',
              model: '/home/user/models/Very-Long-Model-Name-120B-A12B-Instruct-IQ4_NL-Extra-Long-Suffix.gguf',
              enabled: true,
            ),
          ]),
        ),
      ],
    );
    await tester.pumpAndSettle();

    expect(tester.takeException(), isNull);
    expect(
      find.text('Very-Long-Model-Name-120B-A12B-Instruct-IQ4_NL-Extra-Long-Suffix.gguf'),
      findsOneWidget,
    );
  });
}

class _StaticActiveProvider extends ActiveProviderNotifier {
  final String value;
  _StaticActiveProvider(this.value);
  @override
  Future<String> build() async => value;
}

class _StaticProviderList extends ProviderListNotifier {
  final List<ProviderConfig> items;
  _StaticProviderList(this.items);
  @override
  Future<List<ProviderConfig>> build() async => items;
}
