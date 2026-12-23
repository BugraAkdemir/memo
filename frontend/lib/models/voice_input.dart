/// Voice input on this computer — mirrors Go `models.VoiceInputStatus`.
class VoiceInputStatus {
  /// off, engine_missing, downloading, starting, ready or error.
  final String state;
  final bool enabled;

  /// Why it could not be switched on, a sentence in the interface language.
  final String error;
  final int done;
  final int total;
  final double percent;

  /// Bytes that switching it on downloads first, 0 when nothing is missing.
  final int toDownload;

  const VoiceInputStatus({
    this.state = 'off',
    this.enabled = false,
    this.error = '',
    this.done = 0,
    this.total = 0,
    this.percent = 0,
    this.toDownload = 0,
  });

  /// On its way: the state changes by itself.
  bool get busy => state == 'downloading' || state == 'starting';

  factory VoiceInputStatus.fromJson(Map<String, dynamic> json) =>
      VoiceInputStatus(
        state: json['state'] is String ? json['state'] as String : 'off',
        enabled: json['enabled'] == true,
        error: json['error'] is String ? json['error'] as String : '',
        done: (json['done'] as num?)?.toInt() ?? 0,
        total: (json['total'] as num?)?.toInt() ?? 0,
        percent: (json['percent'] as num?)?.toDouble() ?? 0,
        toDownload: (json['to_download'] as num?)?.toInt() ?? 0,
      );
}
