package com.demo.demo_app.Controller;

import com.demo.demo_app.Service.testServiceB;
import io.github.siddhant71.featureflag.FlagClient;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class testControllerB {

    private static final String FLAG = "feature-b-2026-11-01";

    private final FlagClient ff;
    private final testServiceB service;

    public testControllerB(FlagClient ff, testServiceB service) {
        this.ff = ff;
        this.service = service;
    }

    // GET /b?user=ravi123
    // execute() picks new or old (like if-else with isEnabled), and also reports errors and speed.
    @GetMapping("/b")
    public String b(@RequestParam String user) {
        return ff.execute(FLAG, user, service::newVersion, service::oldVersion);
    }
}
