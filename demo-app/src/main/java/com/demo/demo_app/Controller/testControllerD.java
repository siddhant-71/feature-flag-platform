package com.demo.demo_app.Controller;

import com.demo.demo_app.Service.testServiceD;
import com.demo.demo_app.Service.testServiceD.Receipt;
import io.github.siddhant71.featureflag.FlagClient;
import jakarta.validation.constraints.NotBlank;
import jakarta.validation.constraints.Positive;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

// Different approach from A, B, C: no if-else here.
// ff.execute() picks new or old, times it, and reports errors and speed to the platform.
// recordBusiness() reports whether the checkout itself worked.
// So the Canary Engine can judge this flag and roll it back on its own.
@RestController
public class testControllerD {

    private static final String FLAG = "feature-d-2026-11-01";

    private final FlagClient ff;
    private final testServiceD service;

    public testControllerD(FlagClient ff, testServiceD service) {
        this.ff = ff;
        this.service = service;
    }

    // GET /d/checkout?user=ravi123&amount=1500
    @GetMapping("/d/checkout")
    public Receipt checkout(@RequestParam @NotBlank String user, @RequestParam @Positive double amount) {
        try {
            Receipt receipt = ff.execute(FLAG, user,
                    () -> service.newCheckout(amount),
                    () -> service.oldCheckout(amount));
            ff.recordBusiness(FLAG, user, "checkout", false);
            return receipt;
        } catch (RuntimeException e) {
            ff.recordBusiness(FLAG, user, "checkout", true);
            throw e;
        }
    }
}
