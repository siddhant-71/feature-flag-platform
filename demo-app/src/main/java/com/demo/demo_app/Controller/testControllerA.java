package com.demo.demo_app.Controller;

import com.demo.demo_app.Service.testServiceA;
import io.github.siddhant71.featureflag.FlagClient;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class testControllerA {

    private static final String FLAG = "feature-a-2026-11-01";

    private final FlagClient ff;
    private final testServiceA service;

    public testControllerA(FlagClient ff, testServiceA service) {
        this.ff = ff;
        this.service = service;
    }

    // GET /a?user=ravi123
    // execute() picks new or old (like if-else with isEnabled), and also reports errors and speed.
    @GetMapping("/a")
    public String a(@RequestParam String user) {
        return ff.execute(FLAG, user, service::newVersion, service::oldVersion);
    }
}
