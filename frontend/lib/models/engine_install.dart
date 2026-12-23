/// Installation of the engine that runs local models — mirrors Go
/// `llama.InstallStatus`.
class EngineInstallStatus {
  final bool running;

  /// download, install or build (from source).
  final String step;
  final int percent;

  /// Why the last installation failed, a sentence in the interface language.
  final String error;

  const EngineInstallStatus({
    this.running = false,
    this.step = '',
    this.percent = 0,
    this.error = '',
  });

  factory EngineInstallStatus.fromJson(Map<String, dynamic> json) =>
      EngineInstallStatus(
        running: json['running'] == true,
        step: json['step'] is String ? json['step'] as String : '',
        percent: (json['percent'] as num?)?.toInt() ?? 0,
        error: json['error'] is String ? json['error'] as String : '',
      );
}
