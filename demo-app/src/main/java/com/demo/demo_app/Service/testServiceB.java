package com.demo.demo_app.Service;

import org.springframework.stereotype.Service;

@Service
public class testServiceB {

    public String oldVersion() {
        System.out.println("B-Old");
        return "B-Old";
    }

    public String newVersion() {
        System.out.println("B-New");
        return "B-New";
    }
}
