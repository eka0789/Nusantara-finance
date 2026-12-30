import 'dart:async';

class PushMessage {
  const PushMessage({
    required this.id,
    required this.title,
    required this.body,
    required this.receivedAt,
    this.deepLinkPath,
    this.read = false,
  });

  final String id;
  final String title;
  final String body;
  final DateTime receivedAt;
  final String? deepLinkPath;
  final bool read;

  PushMessage copyWith({bool? read}) => PushMessage(
        id: id,
        title: title,
        body: body,
        receivedAt: receivedAt,
        deepLinkPath: deepLinkPath,
        read: read ?? this.read,
      );
}

/// Push notification service abstraction (decoupled from FCM/APNs credentials).
abstract class PushNotificationService {
  Future<String?> registerDeviceToken();
  Stream<PushMessage> get messages;
}

class LocalPushNotificationService implements PushNotificationService {
  final _controller = StreamController<PushMessage>.broadcast();

  @override
  Future<String?> registerDeviceToken() async => 'local-sandbox-push-token';

  @override
  Stream<PushMessage> get messages => _controller.stream;

  void emitLocal(PushMessage msg) => _controller.add(msg);

  void dispose() => _controller.close();
}
