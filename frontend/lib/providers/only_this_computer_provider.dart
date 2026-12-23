import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../models/provider_models.dart';
import '../models/words_destination.dart';
import 'auth_gate_provider.dart';
import 'chat_provider.dart';
import 'gate_guard.dart';

/// The switch "Only on this computer" (Settings › Privacy).
class OnlyThisComputer {
  final bool enabled;

  /// "Local model" really runs on the computer Memo runs on. It does not when
  /// the engine's address was set to another one.
  final bool localModelHere;

  const OnlyThisComputer({this.enabled = false, this.localModelHere = true});

  factory OnlyThisComputer.fromJson(Map<String, dynamic> json) =>
      OnlyThisComputer(
        enabled: json['enabled'] == true,
        localModelHere: json['local_model_on_this_computer'] != false,
      );
}

/// null while it is not known: the gate is closed, or the backend is older than
/// the switch. A failed read stays an error, so that the settings page can say
/// so; the chat, which reads this ambiently, only looks at the value.
final onlyThisComputerProvider =
    AsyncNotifierProvider<OnlyThisComputerNotifier, OnlyThisComputer?>(
      OnlyThisComputerNotifier.new,
    );

class OnlyThisComputerNotifier extends AsyncNotifier<OnlyThisComputer?> {
  @override
  Future<OnlyThisComputer?> build() async {
    final blocked = ref.watch(
      authGateProvider.select((g) => authGateBlocked(g.valueOrNull)),
    );
    if (blocked) return null;
    try {
      return OnlyThisComputer.fromJson(
        await ref.read(apiClientProvider).getOnlyThisComputer(),
      );
    } on DioException catch (e) {
      final status = e.response?.statusCode;
      if (status == 404 || status == 501) return null;
      rethrow;
    }
  }

  /// Throws when it could not be saved; the shown state then stays as it was.
  Future<void> setEnabled(bool on) async {
    final json = await ref.read(apiClientProvider).setOnlyThisComputer(on);
    state = AsyncData(OnlyThisComputer.fromJson(json));
  }
}

/// The company behind a Subscriptions model: one account's models can come from
/// another vendor than their names suggest, so the backend is asked. '' when it
/// does not say.
final subscriptionVendorProvider = FutureProvider.autoDispose
    .family<String, String>((ref, model) async {
      try {
        final list = await ref
            .read(apiClientProvider)
            .listProviderModels(kSubscriptionsProviderName);
        final owner =
            list.models.where((m) => m.id == model).firstOrNull?.ownedBy ?? '';
        return vendorOfSubscription(owner);
      } catch (e) {
        debugPrint('only_this_computer: owner of $model unknown: $e');
        return '';
      }
    });
