package com.demo.demo_app.Config;

import io.github.siddhant71.featureflag.FlagClient;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;

// One FlagClient for the whole app, shared by every controller.
@Configuration
public class FlagConfig {

    @Bean(destroyMethod = "close") // on shutdown, sends the last health notes
    public FlagClient flagClient(
            @Value("${ff.api-url}") String apiUrl,
            @Value("${ff.stream-url}") String streamUrl,
            @Value("${ff.api-key}") String apiKey) {
        return FlagClient.builder()
                .apiUrl(apiUrl)
                .streamUrl(streamUrl)
                .apiKey(apiKey)
                .build();
    }
}
