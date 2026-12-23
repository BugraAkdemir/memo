import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/core/theme.dart';
import 'package:memo_flutter/models/gpu_info.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/models_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/screens/model_store_screen.dart';

class _Nothing implements HttpClientAdapter {
  @override
  Future<ResponseBody> fetch(RequestOptions o, Stream<Uint8List>? r, Future<void>? c) async =>
      ResponseBody.fromString('null', 404, headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      });
  @override
  void close({bool force = false}) {}
}

void main() {
  // The chip with the graphics card of the computer left the tabs so little
  // room that "My models" could be neither seen nor reached on a phone.
  for (final locale in MemoLocale.values) {
    testWidgets('both tabs can be reached on a phone (${locale.name})', (tester) async {
      L10n.setLocale(locale);
      addTearDown(() => L10n.setLocale(MemoLocale.en));
      tester.view.physicalSize = const Size(360, 740);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      SharedPreferences.setMockInitialValues({});
      final prefs = await SharedPreferences.getInstance();
      final api = MemoApiClient(baseUrl: 'http://memo.test');
      api.dio.httpClientAdapter = _Nothing();
      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            prefsProvider.overrideWithValue(prefs),
            apiClientProvider.overrideWithValue(api),
            gpuInfoProvider.overrideWith(
              (ref) async => const GPUInfo(
                type: 'nvidia',
                name: 'NVIDIA GeForce RTX 4070 Laptop GPU',
                vramMb: 8188,
                ramTotalMb: 32000,
              ),
            ),
          ],
          child: MaterialApp(
            theme: MemoTheme.themeData,
            home: const Scaffold(body: ModelStoreScreen()),
          ),
        ),
      );
      await tester.pump(const Duration(seconds: 1));
      int shown() => tester.widget<IndexedStack>(find.byType(IndexedStack).first).index!;
      expect(shown(), 0);
      final mine = find.text(L10n.t('tab_my_models'));
      expect(tester.getRect(mine).right, lessThan(360));
      await tester.tap(mine);
      await tester.pump(const Duration(seconds: 1));
      expect(shown(), 1);
      await tester.pumpWidget(const SizedBox.shrink());
      await tester.pump(const Duration(seconds: 1));
    });
  }
}
