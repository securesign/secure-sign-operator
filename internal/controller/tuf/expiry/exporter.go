package expiry

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const (
	Command          = "tuf-expiry-exporter"
	ExpirationMetric = "rhtas_tuf_expiration_timestamp_seconds"
	CollectionMetric = "rhtas_tuf_expiration_collection_success"
	InstanceLabel    = "rhtas_instance"
	CommonNameLabel  = "common_name"
)

type collector struct {
	repo       fs.FS
	expiration *prometheus.Desc
	success    *prometheus.Desc
}

func newCollector(repo fs.FS, instance string) *collector {
	labels := prometheus.Labels{InstanceLabel: instance}
	return &collector{
		repo: repo,
		expiration: prometheus.NewDesc(
			ExpirationMetric, "Expiration time of published TUF metadata or active certificates, in Unix seconds.",
			[]string{"kind", "role", "component", "certificate", CommonNameLabel}, labels,
		),
		success: prometheus.NewDesc(
			CollectionMetric, "Whether the exporter successfully read all published expiration data.",
			nil, labels,
		),
	}
}

func (c *collector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.expiration
	ch <- c.success
}

func (c *collector) Collect(ch chan<- prometheus.Metric) {
	metrics, err := c.collect()
	success := 1.0
	if err != nil {
		log.Printf("read TUF expiration data: %v", err)
		success = 0
	}
	ch <- prometheus.MustNewConstMetric(c.success, prometheus.GaugeValue, success)
	for _, metric := range metrics {
		ch <- metric
	}
}

// collect turns a panic into a collection error. The registry runs collectors in
// their own goroutines, where net/http cannot recover a panic, and a crashing
// sidecar would make the TUF pod NotReady.
func (c *collector) collect() (metrics []prometheus.Metric, err error) {
	defer func() {
		if r := recover(); r != nil {
			metrics, err = nil, fmt.Errorf("panic while reading the repository: %v", r)
		}
	}()
	result, err := readDeadlines(c.repo, time.Now())
	for role, expiration := range result.roles {
		metrics = append(metrics, prometheus.MustNewConstMetric(c.expiration, prometheus.GaugeValue, float64(expiration.Unix()), "metadata", role, "", "", ""))
	}
	for cert, expiration := range result.certificates {
		metrics = append(metrics, prometheus.MustNewConstMetric(c.expiration, prometheus.GaugeValue, float64(expiration.Unix()), "certificate", "", cert.component, cert.fingerprint, cert.commonName))
	}
	return metrics, err
}

func metricsHandler(repo fs.FS, instance string) http.Handler {
	registry := prometheus.NewRegistry()
	registry.MustRegister(newCollector(repo, instance))
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
	return mux
}

// Run starts the exporter without starting the operator or connecting to Kubernetes.
func Run(args []string) error {
	flags := flag.NewFlagSet(Command, flag.ContinueOnError)
	address := flags.String("listen-address", ":9090", "Address on which to serve metrics")
	repository := flags.String("repository", "", "Path to the published TUF repository")
	instance := flags.String("instance", "", "Name of the Securesign or standalone Tuf instance")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *repository == "" || *instance == "" || flags.NArg() != 0 {
		return fmt.Errorf("provide --repository and --instance")
	}
	server := http.Server{
		Addr:              *address,
		Handler:           metricsHandler(os.DirFS(*repository), *instance),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	log.Printf("serving TUF expiration metrics for instance %q from %s on %s", *instance, *repository, *address)
	serve(&server, time.Second, time.Minute)
	return nil
}

// serve retries instead of returning on listener errors. The exporter runs in the
// TUF pod, so exiting would put the container in CrashLoopBackOff, make the pod
// NotReady, and stop TUF serving. A missing scrape raises the unavailable alert.
func serve(server *http.Server, delay, maxDelay time.Duration) {
	for {
		err := server.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			return
		}
		log.Printf("serve metrics: %v; retrying in %s", err, delay)
		time.Sleep(delay)
		delay = min(2*delay, maxDelay)
	}
}
