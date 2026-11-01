package com.demo.demo_app.Service;

import java.util.concurrent.ThreadLocalRandom;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Service;

// Checkout with a discount. Old and new give different discounts.
// The new one can be made slow or failing (application.yaml) to test an auto-rollback.
@Service
public class testServiceD {

    public record Receipt(String version, double amount, double discount, double total) {}

    private final double errorRate;
    private final long slowMs;

    public testServiceD(
            @Value("${demo.feature-d.error-rate:0}") double errorRate,
            @Value("${demo.feature-d.slow-ms:0}") long slowMs) {
        this.errorRate = errorRate;
        this.slowMs = slowMs;
    }

    // Old: flat 5% off.
    public Receipt oldCheckout(double amount) {
        double discount = round(amount * 0.05);
        return new Receipt("D-Old", amount, discount, round(amount - discount));
    }

    // New: 10% off for orders of 1000 or more, 2% off below that.
    public Receipt newCheckout(double amount) {
        if (slowMs > 0) {
            try {
                Thread.sleep(slowMs);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        }
        if (ThreadLocalRandom.current().nextDouble() < errorRate) {
            throw new IllegalStateException("D-New checkout failed");
        }
        double rate = amount >= 1000 ? 0.10 : 0.02;
        double discount = round(amount * rate);
        return new Receipt("D-New", amount, discount, round(amount - discount));
    }

    private static double round(double v) {
        return Math.round(v * 100) / 100.0;
    }
}
