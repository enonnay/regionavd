package local.regionavd.probe;

import android.app.Activity;
import android.app.Instrumentation;
import android.content.Context;
import android.location.Location;
import android.location.LocationListener;
import android.location.LocationManager;
import android.os.Bundle;
import android.os.SystemClock;

import org.json.JSONException;
import org.json.JSONObject;

import java.time.ZoneId;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;

public final class GuestProbe extends Instrumentation {
    private Bundle arguments;

    @Override
    public void onCreate(Bundle arguments) {
        this.arguments = arguments;
        start();
    }

    @Override
    public void onStart() {
        Bundle result = new Bundle();
        try {
            Context context = getTargetContext();
            JSONObject reading = new JSONObject();
            reading.put("timezone", ZoneId.systemDefault().getId());
            reading.put("locale", context.getResources().getConfiguration().getLocales()
                    .get(0).toLanguageTag());
            reading.put("gps", JSONObject.NULL);
            try {
                LocationManager manager = context.getSystemService(LocationManager.class);
                Location location = readLocation(context, manager);
                if (location == null) {
                    reading.put("error", "Android GPS has no last known fix");
                } else {
                    JSONObject gps = new JSONObject();
                    gps.put("latitude", location.getLatitude());
                    gps.put("longitude", location.getLongitude());
                    gps.put("time_unix_ms", location.getTime());
                    reading.put("gps", gps);
                }
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                reading.put("error", "GPS probe interrupted");
            } catch (RuntimeException e) {
                reading.put("error", e.toString());
            }
            result.putString("regionavd", reading.toString());
            finish(Activity.RESULT_OK, result);
        } catch (JSONException | RuntimeException e) {
            result.putString("error", e.toString());
            finish(Activity.RESULT_CANCELED, result);
        }
    }

    private Location readLocation(Context context, LocationManager manager)
            throws InterruptedException {
        String provider = LocationManager.GPS_PROVIDER;
        if (!manager.isProviderEnabled(provider)) {
            throw new IllegalStateException("Android GPS provider is disabled");
        }
        boolean applying = arguments.containsKey("lat");
        double lat = applying ? Double.parseDouble(arguments.getString("lat")) : 0;
        double lon = applying ? Double.parseDouble(arguments.getString("lon")) : 0;
        long started = SystemClock.elapsedRealtimeNanos();
        AtomicReference<Location> observed = new AtomicReference<>();
        CountDownLatch ready = new CountDownLatch(1);
        LocationListener listener = location -> {
            if (location.getElapsedRealtimeNanos() < started) {
                return;
            }
            if (!applying || (Math.abs(location.getLatitude() - lat) <= 0.0002
                    && Math.abs(location.getLongitude() - lon) <= 0.0002)) {
                observed.set(location);
                ready.countDown();
            }
        };
        manager.requestLocationUpdates(provider, 0, 0, context.getMainExecutor(), listener);
        try {
            if (ready.await(applying ? 16_000 : 1_500, TimeUnit.MILLISECONDS)) {
                return observed.get();
            }
            Location last = manager.getLastKnownLocation(provider);
            if (applying && last != null && last.getElapsedRealtimeNanos() < started) {
                throw new IllegalStateException("Android GPS did not report a fresh fix after geo fix");
            }
            return last;
        } finally {
            manager.removeUpdates(listener);
        }
    }
}
