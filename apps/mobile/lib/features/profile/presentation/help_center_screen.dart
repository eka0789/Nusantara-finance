import 'package:flutter/material.dart';

import '../../../core/theme/app_theme.dart';

/// Screen 20: Help Center screen.
class HelpCenterScreen extends StatelessWidget {
  const HelpCenterScreen({super.key});

  @override
  Widget build(BuildContext context) {
    const faqs = [
      ('Why did my transfer show status UNKNOWN?', 'Network timeouts are never assumed failed or completed. Check Transaction History or wait for automatic reconciliation before retrying.'),
      ('How is my balance verified?', 'Every wallet balance is backed 1:1 by immutable double-entry PostgreSQL ledger entries.'),
      ('How do I enable biometrics or MFA?', 'Open Profile → Security to enable biometric unlock and 6-digit TOTP multi-factor authentication.'),
    ];

    return Scaffold(
      appBar: AppBar(title: const Text('Help Center')),
      body: ListView(
        padding: const EdgeInsets.all(20),
        children: [
          const Text('Frequently Asked Questions', style: TextStyle(fontSize: 20, fontWeight: FontWeight.bold, color: AppColors.navy)),
          const SizedBox(height: 16),
          ...faqs.map((faq) => Card(
                margin: const EdgeInsets.only(bottom: 12),
                child: ExpansionTile(
                  title: Text(faq.$1, style: const TextStyle(fontWeight: FontWeight.w600, color: AppColors.navy)),
                  children: [
                    Padding(
                      padding: const EdgeInsets.fromLTRB(16, 0, 16, 16),
                      child: Text(faq.$2, style: const TextStyle(color: AppColors.textSecondary, height: 1.4)),
                    ),
                  ],
                ),
              )),
        ],
      ),
    );
  }
}
