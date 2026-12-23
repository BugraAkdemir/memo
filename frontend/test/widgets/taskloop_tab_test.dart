import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/core/theme.dart';
import 'package:memo_flutter/models/provider_config.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart'
    show apiClientProvider, errorMessageProvider;
import 'package:memo_flutter/providers/provider_provider.dart';
import 'package:memo_flutter/widgets/settings/tabs/taskloop_tab.dart';

// O12 regression: the granularity row (a label + 3 localized ChoiceChips)
// was a plain Row with no scroll/flex protection — Turkish's longer chip
// labels ("literal", "hibrit" plus the "Adım ayrıştırma" label) can overflow
// it at a narrow width, the same class of bug the auth gate footer had
// (AGENTS.md's Flutter Gotchas: "A Row of buttons that fits in one language
// can overflow in another"). Turkish is the widest label set in this app, so
// it's the locale that actually exercises the risk.
//
// Pumped as TaskLoopGranularityRow in isolation (extracted from
// _TaskLoopTabState._granularity) rather than the whole TaskLoopTab: the
// full tab has other, unrelated pre-existing narrow-width overflow spots
// (a DropdownButtonFormField without isExpanded, an unconstrained panel
// header Row) that are a separate, out-of-scope problem and would make a
// full-widget test fail for reasons that have nothing to do with this fix.
void main() {
  testWidgets('TaskLoopGranularityRow does not overflow at a narrow width under Turkish', (tester) async {
    L10n.setLocale(MemoLocale.tr);
    addTearDown(() => L10n.setLocale(MemoLocale.en));

    tester.view.physicalSize = const Size(280, 200);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);

    await tester.pumpWidget(MaterialApp(
      home: Builder(
        builder: (context) => Scaffold(
          body: TaskLoopGranularityRow(
            color: MemoTheme.of(context),
            value: 'hybrid',
            enabled: true,
            onSelect: (_) {},
          ),
        ),
      ),
    ));
    await tester.pumpAndSettle();

    expect(tester.takeException(), isNull,
        reason: 'granularity row must not throw a RenderFlex overflow under Turkish at a narrow width (O12)');
    expect(find.text(L10n.t('taskloop_granularity')), findsOneWidget);
    expect(find.text(L10n.t('taskloop_gran_hybrid')), findsOneWidget);
    expect(find.text(L10n.t('taskloop_gran_literal')), findsOneWidget);
  });

  // The numbers were kept only when Enter was pressed; anything else on the page
  // put the old one back without a word.
  testWidgets('a number is saved when the field is left, and a wrong one is not', (tester) async {
    final saved = <int>[];
    var value = 3;
    late StateSetter update;
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
        body: StatefulBuilder(builder: (context, setState) {
          update = setState;
          return Column(children: [
            TaskLoopNumberField(
              label: 'n',
              value: value,
              min: 1,
              max: 16,
              onSave: (n) {
                saved.add(n);
                setState(() => value = n);
              },
            ),
            const TextField(key: ValueKey('other')),
          ]);
        }),
      ),
    ));
    final field = find.widgetWithText(TextField, 'n');
    final range = L10n.t('taskloop_int_range', {'min': '1', 'max': '16'});

    await tester.enterText(field, '5');
    await tester.tap(find.byKey(const ValueKey('other')));
    await tester.pumpAndSettle();
    expect(saved, [5]);

    await tester.enterText(field, '99');
    await tester.tap(find.byKey(const ValueKey('other')));
    await tester.pumpAndSettle();
    expect(saved, [5], reason: '99 is out of range');
    expect(tester.widget<TextField>(field).decoration!.errorText, range);

    // A refused save brings the saved number back.
    update(() => value = 4);
    await tester.pumpAndSettle();
    expect(tester.widget<TextField>(field).controller!.text, '4');
    expect(tester.widget<TextField>(field).decoration!.errorText, isNull);
  });

  testWidgets('a refused change goes back, and a model without a provider stays visible', (tester) async {
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    final adapter = _SettingsAdapter();
    client.dio.httpClientAdapter = adapter;
    tester.view.physicalSize = const Size(700, 1600);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);

    final container = ProviderContainer(overrides: [
      apiClientProvider.overrideWithValue(client),
      providerListProvider.overrideWith(_NoProviders.new),
      authGateProvider.overrideWith(
        (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
      ),
    ]);
    addTearDown(container.dispose);
    await container.read(authGateProvider.future);
    await tester.pumpWidget(UncontrolledProviderScope(
      container: container,
      child: const MaterialApp(home: Scaffold(body: TaskLoopTab())),
    ));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('taskloop_model_unavailable', {'model': 'old-model'})), findsOneWidget);

    final memory = find.widgetWithText(SwitchListTile, L10n.t('taskloop_task_memory'));
    await tester.tap(memory);
    await tester.pumpAndSettle();
    expect(tester.widget<SwitchListTile>(memory).value, isFalse, reason: 'the backend refused it');
    expect(container.read(errorMessageProvider), contains('disk full'));

    adapter.refuse = false;
    await tester.tap(memory);
    await tester.pumpAndSettle();
    expect(tester.widget<SwitchListTile>(memory).value, isTrue);
    expect(adapter.saved!['coder_model'], 'old-model', reason: 'the other settings go along unchanged');
  });
}

class _NoProviders extends ProviderListNotifier {
  @override
  Future<List<ProviderConfig>> build() async => const [];
}

class _SettingsAdapter implements HttpClientAdapter {
  bool refuse = true;
  Map<String, dynamic>? saved;

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    var code = 200;
    Object body = const <String, Object>{};
    if (options.path == '/api/taskloop/settings') {
      body = {'coder_model': 'old-model', 'task_memory': false, 'max_parallel_steps': 3};
      if (options.method == 'PUT') {
        if (refuse) {
          code = 500;
          body = {'error': 'disk full'};
        } else {
          body = saved = Map<String, dynamic>.from(options.data as Map);
        }
      }
    }
    return ResponseBody.fromString(jsonEncode(body), code, headers: {
      Headers.contentTypeHeader: [Headers.jsonContentType],
    });
  }

  @override
  void close({bool force = false}) {}
}
