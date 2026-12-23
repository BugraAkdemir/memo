import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/friendly_error.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/gpu_info.dart';
import 'package:memo_flutter/models/local_model.dart';
import 'package:memo_flutter/models/provider_config.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/models_provider.dart';
import 'package:memo_flutter/providers/provider_provider.dart';
import 'package:memo_flutter/widgets/model_config_dialog.dart';

class _StubLocalModelsNotifier extends LocalModelsNotifier {
  final List<LocalModel> _models;
  _StubLocalModelsNotifier(this._models);

  @override
  Future<List<LocalModel>> build() async => _models;
}

/// Records what the dialog asks the backend for.
class _Api extends MemoApiClient {
  _Api({this.active = '', this.startError, this.runningEmbedding = ''})
      : super(baseUrl: 'http://memo.test');
  final String runningEmbedding;
  String active;
  final Object? startError;
  final startedCtx = <int>[];

  /// Set to keep a start going until it is completed.
  Completer<void>? loading;

  @override
  Future<void> startModel({
    required String path,
    int ctxSize = 0,
    int gpuLayers = -1,
  }) async {
    await loading?.future;
    if (startError != null) throw startError!;
    startedCtx.add(ctxSize);
  }

  @override
  Future<ServerStatus> getEmbeddingStatus() async => ServerStatus(
        running: runningEmbedding.isNotEmpty,
        modelPath: runningEmbedding,
      );

  @override
  Future<String> getActiveProvider() async => active;

  @override
  Future<void> setActiveProvider(String type) async => active = type;
}

class _NoProviders extends ProviderListNotifier {
  @override
  Future<List<ProviderConfig>> build() async => const [];
}

/// The dialog opened the way the Models screen does it, so it can close itself.
Future<void> _openDialog(
  WidgetTester tester,
  _Api api, {
  LocalModel model = _chatModel,
  ServerStatus status = const ServerStatus(),
}) async {
  tester.view.physicalSize = const Size(1280, 900);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        apiClientProvider.overrideWithValue(api),
        providerListProvider.overrideWith(_NoProviders.new),
        localModelsProvider.overrideWith(() => _StubLocalModelsNotifier([model])),
        modelStatusProvider.overrideWith((ref) => Stream.value(status)),
        activeProviderTypeProvider.overrideWith(
          () => _ActiveFrom(api),
        ),
      ],
      child: MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => TextButton(
              onPressed: () => showDialog<void>(
                context: context,
                builder: (_) => ModelConfigDialog(model: model),
              ),
              child: const Icon(Icons.play_arrow),
            ),
          ),
        ),
      ),
    ),
  );
  await tester.tap(find.byIcon(Icons.play_arrow));
  await tester.pumpAndSettle();
}

class _ActiveFrom extends ActiveProviderNotifier {
  _ActiveFrom(this.api);
  final _Api api;
  @override
  Future<String> build() async => api.active;
}

const _otherEmbedding = LocalModel(
  repoId: 'other/embedding',
  filename: 'other.gguf',
  size: 100000000,
  path: '/tmp/other.gguf',
  isEmbedding: true,
);

const _chatModel = LocalModel(
  repoId: 'LiquidAI/LFM2.5-24B-A2B-GGUF',
  filename: 'LFM2.5-24B-A2B-UD-IQ3_XXS.gguf',
  size: 8912057139,
  path: '/tmp/LFM2.5-24B-A2B-UD-IQ3_XXS.gguf',
  isEmbedding: false,
  supportsTools: true,
  maxContext: 131072,
);

const _embeddingModel = LocalModel(
  repoId: 'nomic-ai/nomic-embed-text-v1.5-GGUF',
  filename: 'nomic-embed-text-v1.5-very-long-quantization-name-Q8_0.gguf',
  size: 274000000,
  path: '/tmp/nomic-embed-text-v1.5.gguf',
  isEmbedding: true,
);

Future<void> _pumpDialog(
  WidgetTester tester, {
  required MemoLocale locale,
  required List<LocalModel> localModels,
  Size surfaceSize = const Size(1280, 800),
  String runningEmbedding = '',
}) async {
  L10n.setLocale(locale);
  tester.view.physicalSize = surfaceSize;
  tester.view.devicePixelRatio = 1.0;
  addTearDown(() {
    tester.view.resetPhysicalSize();
    tester.view.resetDevicePixelRatio();
  });

  await tester.pumpWidget(
    ProviderScope(
      key: ValueKey('${locale.name}-${localModels.length}-${surfaceSize.width}'),
      overrides: [
        localModelsProvider.overrideWith(
          () => _StubLocalModelsNotifier(localModels),
        ),
        apiClientProvider.overrideWithValue(_Api(runningEmbedding: runningEmbedding)),
        modelStatusProvider.overrideWith(
          (ref) => Stream.value(const ServerStatus()),
        ),
      ],
      child: const MaterialApp(
        home: Scaffold(
          body: ModelConfigDialog(model: _chatModel),
        ),
      ),
    ),
  );
  await tester.pumpAndSettle();
}

void main() {
  tearDown(() => L10n.setLocale(MemoLocale.en));

  testWidgets('no-embedding warning wraps cleanly without overflow in TR',
      (tester) async {
    await _pumpDialog(
      tester,
      locale: MemoLocale.tr,
      localModels: const [_chatModel],
    );

    expect(tester.takeException(), isNull);
    expect(find.text(L10n.t('no_embedding_model')), findsOneWidget);
  });

  testWidgets('no-embedding warning wraps cleanly on narrow screens in TR & EN',
      (tester) async {
    for (final locale in [MemoLocale.tr, MemoLocale.en]) {
      await _pumpDialog(
        tester,
        locale: locale,
        localModels: const [_chatModel],
        surfaceSize: const Size(360, 720),
      );

      expect(
        tester.takeException(),
        isNull,
        reason: 'ModelConfigDialog must not overflow at 360px in $locale',
      );
      expect(find.text(L10n.t('no_embedding_model')), findsOneWidget);
    }
  });

  testWidgets('starting a model makes it answer, and undo gives the provider back',
      (tester) async {
    final api = _Api(active: 'openai');
    await _openDialog(tester, api);
    await tester.tap(find.widgetWithText(ElevatedButton, L10n.t('start_model')));
    await tester.pumpAndSettle();

    expect(find.byType(ModelConfigDialog), findsNothing);
    expect(api.active, '');
    expect(
      find.text(L10n.t('model_now_answers', {
        'name': 'LFM2.5-24B-A2B-UD-IQ3_XXS',
      })),
      findsOneWidget,
    );

    await tester.tap(find.text(L10n.t('model_answers_undo')));
    await tester.pumpAndSettle();
    expect(api.active, 'openai');
  });

  for (final fails in [false, true]) {
    testWidgets(
        'a model that ${fails ? 'fails' : 'is ready'} after its window was closed says so',
        (tester) async {
      final api = _Api(
        active: 'openai',
        startError: fails ? const WordedException('The model file is damaged.') : null,
      )..loading = Completer<void>();
      await _openDialog(tester, api);
      await tester.tap(find.widgetWithText(ElevatedButton, L10n.t('start_model')));
      await tester.pump();
      await tester.tapAt(const Offset(5, 5)); // beside the window
      await tester.pump();
      await tester.pump(const Duration(seconds: 1));
      expect(find.byType(ModelConfigDialog), findsNothing);

      api.loading!.complete();
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);
      expect(api.active, fails ? 'openai' : '');
      expect(
        find.textContaining(fails
            ? 'The model file is damaged.'
            : L10n.t('model_now_answers', {'name': 'LFM2.5-24B-A2B-UD-IQ3_XXS'})),
        findsOneWidget,
      );
      expect(find.byIcon(Icons.play_arrow), findsOneWidget, reason: 'the page stays');
    });
  }

  testWidgets('the size is automatic until the person chooses one', (tester) async {
    final api = _Api();
    await _openDialog(tester, api);
    expect(find.byType(Slider), findsNothing);
    await tester.tap(find.widgetWithText(ElevatedButton, L10n.t('start_model')));
    await tester.pumpAndSettle();
    expect(api.startedCtx, [0]);
    // No provider was replaced, so there is nothing to undo.
    expect(find.text(L10n.t('model_answers_undo')), findsNothing);
  });

  testWidgets('a saved size is shown, and automatic forgets it', (tester) async {
    final api = _Api();
    const model = LocalModel(
      repoId: 'r',
      filename: 'm.gguf',
      size: 1,
      path: '/tmp/m.gguf',
      isEmbedding: false,
      maxContext: 40960,
      ctxSize: 12288,
    );
    await _openDialog(tester, api, model: model);
    expect(
      find.text(L10n.t('ctx_size_of_max', {'cur': '12288', 'max': '40960'})),
      findsOneWidget,
    );
    await tester.tap(find.byKey(const Key('ctx_size_auto')));
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(ElevatedButton, L10n.t('start_model')));
    await tester.pumpAndSettle();
    expect(api.startedCtx, [-1]);
  });

  testWidgets('says which running model it replaces', (tester) async {
    await _openDialog(
      tester,
      _Api(),
      status: const ServerStatus(running: true, modelPath: '/tmp/qwen.gguf'),
    );
    expect(
      find.text(L10n.t('model_replaces_running', {'name': 'qwen'})),
      findsOneWidget,
    );
  });

  testWidgets('a failed start shows the reason the backend gives and changes nothing',
      (tester) async {
    final api = _Api(
      active: 'openai',
      startError: const WordedException('The model file is damaged.', code: 'model_damaged'),
    );
    await _openDialog(tester, api);
    await tester.tap(find.widgetWithText(ElevatedButton, L10n.t('start_model')));
    await tester.pumpAndSettle();
    expect(find.textContaining('The model file is damaged.'), findsOneWidget);
    expect(find.byType(ModelConfigDialog), findsOneWidget);
    expect(api.active, 'openai');
  });

  testWidgets('embedding dropdown renders cleanly with long filenames',
      (tester) async {
    await _pumpDialog(
      tester,
      locale: MemoLocale.tr,
      localModels: const [_chatModel, _embeddingModel],
      surfaceSize: const Size(360, 720),
    );

    expect(tester.takeException(), isNull);
    expect(find.byType(DropdownButton<String>), findsOneWidget);
  });

  testWidgets('keeps the running memory model and warns before a switch',
      (tester) async {
    await _pumpDialog(
      tester,
      locale: MemoLocale.en,
      localModels: const [_chatModel, _otherEmbedding, _embeddingModel],
      runningEmbedding: _embeddingModel.path,
    );
    final dropdown = find.byType(DropdownButton<String>);
    // Not the first one in the list, which would switch models unasked.
    expect(
      tester.widget<DropdownButton<String>>(dropdown).value,
      _embeddingModel.path,
    );
    expect(find.text(L10n.t('embedding_switch_warning')), findsNothing);

    tester.widget<DropdownButton<String>>(dropdown).onChanged!(
      _otherEmbedding.path,
    );
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('embedding_switch_warning')), findsOneWidget);
  });
}
