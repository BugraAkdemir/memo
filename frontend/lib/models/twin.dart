class TwinAlias {
  final String channel;
  final String address;
  const TwinAlias(this.channel, this.address);
  factory TwinAlias.fromJson(Map<String, dynamic> j) =>
      TwinAlias(j['channel'] as String, j['address'] as String);
  Map<String, dynamic> toJson() => {'channel': channel, 'address': address};
}

class TwinContact {
  final String id;
  final String name;
  final String policy;
  final List<TwinAlias> aliases;
  final Map<String, dynamic> style;
  const TwinContact(this.id, this.name, this.policy, this.aliases, this.style);
  factory TwinContact.fromJson(Map<String, dynamic> j) => TwinContact(
    j['id'] as String,
    j['name'] as String,
    j['autonomy_policy'] as String,
    (j['aliases'] as List)
        .map((a) => TwinAlias.fromJson(Map<String, dynamic>.from(a as Map)))
        .toList(),
    Map<String, dynamic>.from(j['style'] as Map),
  );
}

class TwinState {
  final List<TwinContact> contacts;
  final Map<String, dynamic> preferences;
  final List<Map<String, dynamic>> projects;
  final List<Map<String, dynamic>> actions;
  final Map<String, dynamic> replyModel;
  final List<Map<String, dynamic>> commitments;
  final List<Map<String, dynamic>> briefings;
  final List<Map<String, dynamic>> auditLog;

  /// How many minutes the owner's time zone is ahead of UTC right now; null from
  /// an older backend.
  final int? timezoneOffset;

  /// Whether a model that can judge automatic replies is set up. Without one
  /// nothing is ever sent by itself.
  final bool decisionReady;
  const TwinState(
    this.contacts,
    this.preferences,
    this.projects, [
    this.actions = const [],
    this.replyModel = const {},
    this.commitments = const [],
    this.briefings = const [],
    this.auditLog = const [],
    this.timezoneOffset,
    this.decisionReady = true,
  ]);
  factory TwinState.fromJson(Map<String, dynamic> j) => TwinState(
    (j['contacts'] as List)
        .map((c) => TwinContact.fromJson(Map<String, dynamic>.from(c as Map)))
        .toList(),
    Map<String, dynamic>.from(j['preferences'] as Map),
    (j['projects'] as List)
        .map((p) => Map<String, dynamic>.from(p as Map))
        .toList(),
    j['actions'] is List
        ? (j['actions'] as List)
              .whereType<Map>()
              .map((a) => Map<String, dynamic>.from(a))
              .toList()
        : [],
    j['reply_model'] is Map
        ? Map<String, dynamic>.from(j['reply_model'] as Map)
        : {},
    j['commitments'] is List
        ? (j['commitments'] as List)
              .whereType<Map>()
              .map((c) => Map<String, dynamic>.from(c))
              .toList()
        : [],
    j['briefings'] is List
        ? (j['briefings'] as List)
              .whereType<Map>()
              .map((c) => Map<String, dynamic>.from(c))
              .toList()
        : [],
    j['audit_log'] is List
        ? (j['audit_log'] as List)
              .whereType<Map>()
              .map((e) => Map<String, dynamic>.from(e))
              .toList()
        : [],
    j['timezone_offset_minutes'] is int ? j['timezone_offset_minutes'] as int : null,
    j['decision_ready'] != false,
  );
}
