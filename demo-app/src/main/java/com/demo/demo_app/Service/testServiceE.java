package com.demo.demo_app.Service;

import org.springframework.stereotype.Service;

// A bad release on purpose: the new version fails for 1 in 20 users (5%).
// That's below the 20% hard limit, so the canary's statistics test has to catch it.
@Service
public class testServiceE {

    public String oldVersion(long userId) {
        System.out.println("Old" + userId);
        return "Old" + userId;
    }

    // Fails when userId mod 20 is 0: 1 out of 20 = 5% of users.
    public String newVersion(long userId) {
        if (userId % 20 == 0) {
            throw new IllegalStateException("New failed for user " + userId);
        }
        System.out.println("New" + userId);
        return "New" + userId;
    }
}
