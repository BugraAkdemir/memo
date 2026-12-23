import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/orchestra_config.dart';
import 'package:memo_flutter/models/provider_config.dart';
import 'package:memo_flutter/models/provider_models.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/orchestra_config_dialog.dart';

class _Api extends MemoApiClient {
  _Api(this.config) : super(baseUrl: 'http://memo.test');

  final OrchestraConfig config;
  OrchestraConfig? saved;
  bool failSave = false;

  @override
  Future<OrchestraConfig> getOrchestraConfig() async => config;
  @override
  Future<void> updateOrchestraConfig(OrchestraConfig config) async {
    if (failSave) throw Exception('disk full');
    saved = config;
  }

  @override
  Future<List<ProviderConfig>> getProviders() async => const [
        ProviderConfig(
          type: 'openrouter',
          name: 'My Router',
          model: 'one',
          models: [ConfiguredModel(id: 'one'), ConfiguredModel(id: 'two')],
          enabled: true,
        ),
        ProviderConfig(type: 'custom', name: kSubscriptionsProviderName, model: 'sub-a', enabled: true),
      ];
  @override
  Future<ProviderModelList> listProviderModels(String name, {bool fresh = false}) async =>
      const ProviderModelList(models: [ProviderModel(id: 'sub-a'), ProviderModel(id: 'sub-b')]);
}

Future<void> _pump(WidgetTester tester, _Api api) async {
  L10n.setLocale(MemoLocale.en);
  tester.view.physicalSize = const Size(1000, 1400);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(ProviderScope(
    overrides: [
      apiClientProvider.overrideWithValue(api),
      authGateProvider.overrideWith(
        (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
      ),
    ],
    // The gate is settled before the dialog reads anything.
    child: MaterialApp(
      home: Scaffold(
        body: Consumer(
          builder: (_, ref, _) => ref.watch(authGateProvider).hasValue
              ? const OrchestraConfigDialog()
              : const SizedBox(),
        ),
      ),
    ),
  ));
  await tester.pumpAndSettle();
}

/// The roles stand below the fold of the dialog, where a finder does not look.
Future<void> _scrollToRoles(WidgetTester tester) async {
  await tester.drag(find.byType(ListView), const Offset(0, -2000));
  await tester.pumpAndSettle();
}

OrchestraConfig _team({String roleType = 'My Router', String roleModel = 'one'}) => OrchestraConfig(
      enabled: true,
      chiefType: 'My Router',
      chiefModel: 'one',
      roles: [
        RoleConfig(role: 'general', enabled: true, modelType: roleType, modelName: roleModel),
      ],
    );

void main() {
  testWidgets('offers every model of a provider, and those of the subscription', (tester) async {
    await _pump(tester, _Api(_team()));
    await tester.tap(find.text(L10n.t('select_model_apply')));
    await tester.pumpAndSettle();
    for (final label in ['My Router → one', 'My Router → two', 'Subscriptions → sub-a', 'Subscriptions → sub-b']) {
      expect(find.textContaining(label), findsWidgets, reason: label);
    }
  });

  testWidgets('a model from the catalogue counts as assigned', (tester) async {
    await _pump(tester, _Api(_team(roleModel: 'picked/in-the-catalogue')));
    await _scrollToRoles(tester);
    expect(find.text(L10n.t('model_not_assigned')), findsNothing);
    expect(find.text('My Router → picked/in-the-catalogue'), findsOneWidget);
  });

  testWidgets('a role found by the type of its provider counts as assigned', (tester) async {
    await _pump(tester, _Api(_team(roleType: 'openrouter')));
    await _scrollToRoles(tester);
    expect(find.text('My Router → one'), findsOneWidget);
    expect(find.text(L10n.t('model_not_assigned')), findsNothing);
  });

  testWidgets('a role without a model is said in the dialog, and opened', (tester) async {
    final api = _Api(_team(roleType: '', roleModel: ''));
    await _pump(tester, api);
    await _scrollToRoles(tester);
    expect(find.text(L10n.t('model_label')), findsNothing);
    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect(api.saved, isNull);
    expect(find.byType(SnackBar), findsNothing);
    expect(find.text(L10n.t('assign_role_models')), findsOneWidget);
    expect(find.text(L10n.t('model_label')), findsOneWidget, reason: 'its card is open');
  });

  testWidgets('a failed save is said in the dialog', (tester) async {
    final api = _Api(_team())..failSave = true;
    await _pump(tester, api);
    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect(find.byType(OrchestraConfigDialog), findsOneWidget);
    expect(find.textContaining('disk full'), findsOneWidget);
  });
}
