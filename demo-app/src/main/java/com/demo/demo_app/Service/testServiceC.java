package com.demo.demo_app.Service;
import org.springframework.stereotype.Service;

@Service
public class testServiceC {

    public String oldVersion() {
        System.out.println("C-Old");
        return "C-Old";
    }

    public String newVersion() {
        System.out.println("C-New");
        return "C-New";
    }
  
}
