import 'package:connectivity_plus/connectivity_plus.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

/// Tracks network availability for offline-safe UX.
/// Tests can override [connectivityProvider] to simulate offline mode cleanly.
final connectivityProvider = StreamProvider<bool>((ref) async* {
  final connectivity = Connectivity();
  final initial = await connectivity.checkConnectivity();
  yield _isConnected(initial);
  await for (final results in connectivity.onConnectivityChanged) {
    yield _isConnected(results);
  }
});

bool _isConnected(List<ConnectivityResult> results) {
  return results.any((r) => r != ConnectivityResult.none);
}

final isOnlineProvider = Provider<bool>((ref) {
  return ref.watch(connectivityProvider).maybeWhen(
        data: (online) => online,
        orElse: () => true,
      );
});
