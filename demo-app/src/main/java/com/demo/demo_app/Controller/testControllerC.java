package com.demo.demo_app.Controller;

import com.demo.demo_app.Service.testServiceC;
import io.github.siddhant71.featureflag.FlagClient;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class testControllerC {

    private static final String FLAG = "feature-c-2026-11-01";

    private final FlagClient ff;
    private final testServiceC service;

    public testControllerC(FlagClient ff, testServiceC service) {
        this.ff = ff;
        this.service = service;
    }

    // GET /c?user=ravi123
    // execute() picks new or old (like if-else with isEnabled), and also reports errors and speed.
    @GetMapping("/c")
    public String c(@RequestParam String user) {
        return ff.execute(FLAG, user, service::newVersion, service::oldVersion);
    }
}
