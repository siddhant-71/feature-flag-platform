package com.demo.demo_app.Service;

import org.springframework.stereotype.Service;

@Service
public class testServiceA {

    public String oldVersion() {
        System.out.println("A-Old");
        return "A-Old";
    }

    public String newVersion() {
        System.out.println("A-New");
        return "A-New";
    }
}
