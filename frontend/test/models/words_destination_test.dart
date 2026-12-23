import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/orchestra_config.dart';
import 'package:memo_flutter/models/provider_config.dart';
import 'package:memo_flutter/models/provider_models.dart';
import 'package:memo_flutter/models/words_destination.dart';

const _openai = ProviderConfig(type: 'openai', name: 'Work', model: 'm', enabled: true);
const _ollama = ProviderConfig(
    type: 'ollama', name: 'Ollama', model: 'llama3', enabled: true, onThisComputer: true);
const _subs = ProviderConfig(
    type: 'custom', name: kSubscriptionsProviderName, model: 'x', baseUrl: 'http://127.0.0.1:1/v1');

void main() {
  setUp(() => L10n.setLocale(MemoLocale.en));

  WordsDestination go(String active,
          {String cli = '', OrchestraConfig? orchestra, bool localHere = true, String subs = ''}) =>
      wordsDestination(
        providers: const [_openai, _ollama, _subs],
        activeProvider: active,
        cliType: cli,
        orchestra: orchestra,
        localModelHere: localHere,
        subscriptionVendor: subs,
      );

  test('the local model and a server on this computer keep the words here', () {
    expect(go('').staysHere, isTrue);
    expect(go('Ollama').staysHere, isTrue);
  });

  test('an engine address on another computer is not "here"', () {
    expect(go('', localHere: false).vendors, [L10n.t('dest_other_computer')]);
  });

  test('a provider is named by its company, not by the name the person gave it', () {
    expect(go('Work').vendors, ['OpenAI']);
  });

  test('subscriptions name the vendor of the account, never this computer', () {
    expect(go(kSubscriptionsProviderName, subs: 'Google').vendors, ['Google']);
    expect(go(kSubscriptionsProviderName).vendors, [L10n.t('dest_subscription_vendor')]);
  });

  test('an own server elsewhere is named by its address', () {
    const own = ProviderConfig(
        type: 'custom', name: 'Mine', model: 'm', baseUrl: 'https://llm.example.com/v1');
    expect(
      wordsDestination(providers: const [own], activeProvider: 'Mine').vendors,
      ['llm.example.com'],
    );
  });

  test('a CLI agent of the chat goes before everything else', () {
    expect(go('', cli: 'claude-code-cli').vendors, ['Anthropic']);
  });

  test('Orchestra names everybody who takes part', () {
    const team = OrchestraConfig(enabled: true, chiefType: 'local', roles: [
      RoleConfig(role: 'backend', enabled: true, modelType: 'Work'),
      RoleConfig(role: 'reviewer', enabled: true, modelType: 'claude'),
      RoleConfig(role: 'planner', enabled: false, modelType: 'gemini'),
    ]);
    expect(go('', orchestra: team).vendors, ['OpenAI', 'Anthropic']);
    const home = OrchestraConfig(enabled: true, chiefType: 'local', roles: [
      RoleConfig(role: 'backend', enabled: true, modelType: 'Ollama'),
    ]);
    expect(go('Work', orchestra: home).staysHere, isTrue);
  });

  test('Auto Route says that it differs', () {
    final d = go(kAutoRouteProviderName);
    expect(d.varies, isTrue);
    expect(d.staysHere, isFalse);
  });

  test('the backend decides whether a provider is on this computer', () {
    expect(ProviderConfig.fromJson(const {'on_this_computer': true}).onThisComputer, isTrue);
    expect(ProviderConfig.fromJson(const {}).onThisComputer, isFalse);
    expect(_ollama.copyWith(model: 'other').onThisComputer, isTrue);
  });
}
