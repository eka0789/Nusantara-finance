import 'package:flutter/material.dart';
import 'package:go_router/go_router.dart';

import '../../../core/theme/app_theme.dart';
import '../../../core/widgets/common_widgets.dart';

/// Screen 12: Payment hub screen (QR, Bill Payments, Transfers).
class PaymentScreen extends StatelessWidget {
  const PaymentScreen({super.key});

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(title: const Text('Payments')),
      body: Column(
        children: [
          const OfflineBanner(),
          Expanded(
            child: ListView(
              padding: const EdgeInsets.all(20),
              children: [
                Card(
                  child: ListTile(
                    leading: const Icon(Icons.qr_code_scanner, color: AppColors.navy),
                    title: const Text('QR Payment', style: TextStyle(fontWeight: FontWeight.w600)),
                    subtitle: const Text('Scan or enter a merchant QR payment code'),
                    trailing: const Icon(Icons.chevron_right),
                    onTap: () => context.push('/qr-scan'),
                  ),
                ),
                const SizedBox(height: 12),
                Card(
                  child: ListTile(
                    leading: const Icon(Icons.receipt_long, color: AppColors.navy),
                    title: const Text('Bill Payments', style: TextStyle(fontWeight: FontWeight.w600)),
                    subtitle: const Text('Electricity, water, telecom, and tuition bills'),
                    trailing: const Icon(Icons.chevron_right),
                    onTap: () => context.push('/bills'),
                  ),
                ),
                const SizedBox(height: 12),
                Card(
                  child: ListTile(
                    leading: const Icon(Icons.send, color: AppColors.navy),
                    title: const Text('Internal Transfer', style: TextStyle(fontWeight: FontWeight.w600)),
                    subtitle: const Text('Instant wallet-to-wallet transfer'),
                    trailing: const Icon(Icons.chevron_right),
                    onTap: () => context.push('/transfer'),
                  ),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}
