import 'dart:typed_data';

import 'package:dio/dio.dart';
// Match the app's supported SDK; newer CI Flutter deprecates this import.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/friendly_error.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/gpu_info.dart';
import 'package:memo_flutter/models/local_model.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/models_provider.dart';
import 'package:memo_flutter/screens/model_store/discover_item.dart';
import 'package:memo_flutter/screens/model_store/discover_tab.dart';
import 'package:memo_flutter/screens/model_store/model_detail_panel.dart';
import 'package:memo_flutter/screens/model_store/my_models_tab.dart';

class _NotFoundAdapter implements HttpClientAdapter {
  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async => ResponseBody.fromString('{}', 404);
  @override
  void close({bool force = false}) {}
}

const _offline = WordedException('Check your internet.', code: 'download_offline');

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://fixture.invalid') {
    dio.httpClientAdapter = _NotFoundAdapter();
  }
  bool online = false;
  final downloads = <String>[], cancelled = <String>[];

  @override
  Future<List<GGUFFile>> getModelFiles(String repoId) async {
    if (!online) throw _offline;
    return const [
      GGUFFile(filename: 'mmproj-F16.gguf', size: 4),
      GGUFFile(filename: 'big-Q4_K_M-00001-of-00003.gguf', size: 900, parts: 3),
    ];
  }

  @override
  Future<List<HFModelResult>> searchModels(String query) async {
    if (!online) throw _offline;
    return [];
  }

  @override
  Future<void> downloadModel(
    String repoId,
    String filename, {
    int expectedSize = 0,
  }) async {
    downloads.add('$repoId/$filename');
  }

  @override
  Future<void> cancelDownload(String repoId, String filename) async {
    cancelled.add('$repoId/$filename');
  }
}

class _Models extends LocalModelsNotifier {
  _Models(this.models);
  final List<LocalModel> models;
  @override
  Future<List<LocalModel>> build() async => models;
}

void main() {
  setUp(() => L10n.setLocale(MemoLocale.en));

  Future<void> pump(
    WidgetTester tester,
    _Api api,
    Widget child, {
    List<DownloadProgress> downloads = const [],
    List<LocalModel> models = const [],
    ServerStatus status = const ServerStatus(),
    Size size = const Size(1400, 1000),
    List<Override> more = const [],
  }) async {
    tester.view.physicalSize = size;
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          apiClientProvider.overrideWithValue(api),
          localModelsProvider.overrideWith(() => _Models(models)),
          gpuInfoProvider.overrideWith((_) async => const GPUInfo()),
          llamaInstalledProvider.overrideWith((_) async => true),
          modelStatusProvider.overrideWith((_) => Stream.value(status)),
          embeddingStatusProvider.overrideWith(
            (_) => Stream.value(const ServerStatus()),
          ),
          downloadProgressProvider.overrideWith((_) => Stream.value(downloads)),
          ...more,
        ],
        child: MaterialApp(home: Scaffold(body: child)),
      ),
    );
    await tester.pumpAndSettle();
  }

  Future<void> close(WidgetTester tester) async {
    await tester.pumpWidget(const SizedBox.shrink());
    await tester.pumpAndSettle();
  }

  testWidgets('a download that stopped says why and goes on with one tap', (
    tester,
  ) async {
    final api = _Api();
    await pump(
      tester,
      api,
      const DownloadBanner(),
      size: const Size(360, 640),
      downloads: const [
        DownloadProgress(
          active: true,
          repoId: 'acme/big',
          filename: 'big.gguf',
          totalBytes: 100,
          downloaded: 95,
          percent: 95,
          error: 'The connection broke off.',
        ),
      ],
    );
    expect(tester.takeException(), isNull);
    expect(find.text('The connection broke off.'), findsOneWidget);
    expect(
      find.text(L10n.t('download_stopped_at', {'percent': '95%'})),
      findsOneWidget,
    );
    await tester.tap(find.text(L10n.t('download_resume')));
    await tester.pumpAndSettle();
    expect(api.downloads, ['acme/big/big.gguf']);
    await tester.tap(find.byTooltip(L10n.t('download_discard')));
    await tester.pumpAndSettle();
    expect(api.cancelled, ['acme/big/big.gguf']);
    await close(tester);
  });

  testWidgets('a file being copied has progress but nothing to continue', (
    tester,
  ) async {
    await pump(
      tester,
      _Api(),
      const DownloadBanner(),
      downloads: const [
        DownloadProgress(
          active: true,
          filename: 'mine.gguf',
          error: 'Disk full.',
          isImport: true,
        ),
      ],
    );
    expect(find.text('mine.gguf'), findsOneWidget);
    expect(find.byKey(const Key('download_resume')), findsNothing);
    await close(tester);
  });

  testWidgets('without a connection a model page offers to try again', (
    tester,
  ) async {
    final api = _Api();
    await pump(
      tester,
      api,
      const ModelDetailPanel(
        item: DiscoverItem(
          repoId: 'acme/big',
          author: 'acme',
          displayName: 'Big',
          description: '',
          supportsTools: true,
          supportsVision: false,
          supportsCode: false,
          isEmbedding: false,
          downloads: 0,
          likes: 0,
          tags: [],
          isCurated: false,
        ),
      ),
    );
    expect(find.text('Check your internet.'), findsOneWidget);
    expect(find.text(L10n.t('no_files_found')), findsNothing);
    api.online = true;
    await tester.tap(find.text(L10n.t('retry')));
    await tester.pumpAndSettle();
    expect(find.text('Check your internet.'), findsNothing);
    // The vision add-on is not offered; the model in three files is one choice.
    final button = find.textContaining(L10n.t('download'));
    await tester.ensureVisible(button.last);
    await tester.tap(button.last);
    await tester.pump();
    expect(api.downloads, ['acme/big/big-Q4_K_M-00001-of-00003.gguf']);
    await tester.pump(const Duration(seconds: 5));
    await close(tester);
  });

  testWidgets('a search without a connection is not an empty result', (
    tester,
  ) async {
    final api = _Api();
    await pump(
      tester,
      api,
      const DiscoverTab(isActive: true),
      more: [modelSearchQueryProvider.overrideWith((ref) => 'llama')],
    );
    expect(find.text('Check your internet.'), findsOneWidget);
    expect(find.text(L10n.t('no_search_results')), findsNothing);
    api.online = true;
    await tester.tap(find.text(L10n.t('retry')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('no_search_results')), findsOneWidget);
    await close(tester);
  });

  testWidgets('a model in a repository folder is shown as running', (
    tester,
  ) async {
    LocalModel model(String path, {int missing = 0}) => LocalModel(
      repoId: 'acme/big',
      filename: 'nested/$path',
      size: 5,
      path: '/data/models/nested/$path',
      isEmbedding: false,
      missingParts: missing,
    );
    final api = _Api();
    await pump(
      tester,
      api,
      const MyModelsTab(),
      models: [
        model('run.gguf'),
        model('big-00001-of-00003.gguf', missing: 2),
      ],
      status: const ServerStatus(
        running: true,
        modelPath: '/data/models/nested/run.gguf',
      ),
    );
    expect(find.text(L10n.t('running_now')), findsOneWidget);
    expect(find.text(L10n.t('stop_model')), findsOneWidget);
    // A model with parts missing cannot start; the rest can be fetched.
    expect(find.text(L10n.t('start_model')), findsNothing);
    expect(find.text(L10n.t('model_parts_missing', {'n': '2'})), findsOneWidget);
    await tester.tap(find.text(L10n.t('download_the_rest')));
    await tester.pumpAndSettle();
    expect(api.downloads, ['acme/big/nested/big-00001-of-00003.gguf']);
    await close(tester);
  });
}
