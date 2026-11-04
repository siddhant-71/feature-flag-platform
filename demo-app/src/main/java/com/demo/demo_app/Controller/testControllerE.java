package com.demo.demo_app.Controller;

import com.demo.demo_app.Service.testServiceE;
import io.github.siddhant71.featureflag.FlagClient;
import jakarta.validation.constraints.PositiveOrZero;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

// Bad release test: the new version fails for 1 in 20 users (5%).
@RestController
public class testControllerE {

    private static final String FLAG = "feature-e-2026-11-03";

    private final FlagClient ff;
    private final testServiceE service;

    public testControllerE(FlagClient ff, testServiceE service) {
        this.ff = ff;
        this.service = service;
    }

    // GET /e?user=123
    @GetMapping("/e")
    public String e(@RequestParam @PositiveOrZero long user) {
        return ff.execute(FLAG, String.valueOf(user),
                () -> service.newVersion(user),
                () -> service.oldVersion(user));
    }
}
