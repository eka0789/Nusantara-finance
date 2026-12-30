import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../../core/notifications/push_service.dart';
import '../../../core/providers.dart';
import '../../../core/theme/app_theme.dart';

final notificationsInboxProvider = StateProvider<List<PushMessage>>((ref) => const []);

const _allowedDeepLinkPrefixes = <String>[
  '/home',
  '/accounts',
  '/wallet',
  '/transactions',
  '/notifications',
  '/profile',
  '/security',
  '/help',
];

bool _isAllowedDeepLink(String? path) {
  if (path == null || path.isEmpty || path.contains('..') || !path.startsWith('/')) {
    return false;
  }
  return _allowedDeepLinkPrefixes.any((prefix) => path == prefix || path.startsWith('$prefix/'));
}

/// Screen 17: Notifications inbox with allowlisted deep-link navigation.
class NotificationsScreen extends ConsumerWidget {
  const NotificationsScreen({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final items = ref.watch(notificationsInboxProvider);
    final pushStream = ref.watch(pushServiceProvider).messages;

    return Scaffold(
      appBar: AppBar(title: const Text('Notifications')),
      body: StreamBuilder<PushMessage>(
        stream: pushStream,
        builder: (context, snapshot) {
          final all = [
            if (snapshot.hasData) snapshot.data!,
            ...items,
          ];
          if (all.isEmpty) {
            return const Center(
              child: Text('You have no new notifications.', style: TextStyle(color: AppColors.textSecondary)),
            );
          }
          return ListView.builder(
            padding: const EdgeInsets.all(16),
            itemCount: all.length,
            itemBuilder: (_, i) {
              final msg = all[i];
              return Card(
                margin: const EdgeInsets.only(bottom: 10),
                child: ListTile(
                  leading: const Icon(Icons.notifications_active, color: AppColors.gold),
                  title: Text(msg.title, style: const TextStyle(fontWeight: FontWeight.w600)),
                  subtitle: Text(msg.body),
                  onTap: _isAllowedDeepLink(msg.deepLinkPath) ? () => context.push(msg.deepLinkPath!) : null,
                ),
              );
            },
          );
        },
      ),
    );
  }
}
