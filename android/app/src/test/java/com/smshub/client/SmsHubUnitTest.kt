package com.smshub.client

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class SmsHubUnitTest {
    @Test
    fun buildWsUrlHandlesHttpsHttpAndWs() {
        assertEquals("wss://sms.example.com/ws/device", SmsParser.buildWsUrl("https://sms.example.com/"))
        assertEquals("ws://127.0.0.1:8787/ws/device", SmsParser.buildWsUrl("http://127.0.0.1:8787"))
        assertEquals("wss://sms.example.com/ws/device", SmsParser.buildWsUrl("sms.example.com"))
        assertEquals("wss://sms.example.com/ws/device", SmsParser.buildWsUrl("wss://sms.example.com/ws/device"))
        assertNull(SmsParser.buildWsUrl("   "))
    }

    @Test
    fun computeReconnectBackoffMatchesSpec() {
        assertEquals(2_000L, SmsParser.computeReconnectDelayMs(0))
        assertEquals(5_000L, SmsParser.computeReconnectDelayMs(1))
        assertEquals(10_000L, SmsParser.computeReconnectDelayMs(2))
        assertEquals(30_000L, SmsParser.computeReconnectDelayMs(3))
        assertEquals(30_000L, SmsParser.computeReconnectDelayMs(10))
    }

    @Test
    fun sha256HexIsDeterministic() {
        val h1 = SmsParser.sha256Hex("sync|1|1|10086|1796605600000|hello")
        val h2 = SmsParser.sha256Hex("sync|1|1|10086|1796605600000|hello")
        assertEquals(64, h1.length)
        assertEquals(h1, h2)
    }
}
