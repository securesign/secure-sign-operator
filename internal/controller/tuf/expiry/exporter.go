package expiry

import (
	"context"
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
	readFile   readRepositoryFile
	expiration *prometheus.Desc
	success    *prometheus.Desc
}

func newCollector(readFile readRepositoryFile, instance string) *collector {
	labels := prometheus.Labels{InstanceLabel: instance}
	return &collector{
		readFile: readFile,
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
// their own goroutines, where net/http cannot recover a panic.
func (c *collector) collect() (metrics []prometheus.Metric, err error) {
	defer func() {
		if r := recover(); r != nil {
			metrics, err = nil, fmt.Errorf("panic while reading the repository: %v", r)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	result, err := readDeadlines(ctx, c.readFile, time.Now())
	for role, expiration := range result.roles {
		metrics = append(metrics, prometheus.MustNewConstMetric(c.expiration, prometheus.GaugeValue, float64(expiration.Unix()), "metadata", role, "", "", ""))
	}
	for cert, expiration := range result.certificates {
		metrics = append(metrics, prometheus.MustNewConstMetric(c.expiration, prometheus.GaugeValue, float64(expiration.Unix()), "certificate", "", cert.component, cert.fingerprint, cert.commonName))
	}
	return metrics, err
}

func metricsHandler(readFile readRepositoryFile, instance string) http.Handler {
	registry := prometheus.NewRegistry()
	registry.MustRegister(newCollector(readFile, instance))
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
	return mux
}

// Run starts the exporter without starting the operator or connecting to Kubernetes.
func Run(args []string) error {
	flags := flag.NewFlagSet(Command, flag.ContinueOnError)
	address := flags.String("listen-address", ":9090", "Address on which to serve metrics")
	repository := flags.String("repository", "", "Path to the published TUF repository")
	repositoryURL := flags.String("repository-url", "", "HTTP URL of the published TUF repository")
	instance := flags.String("instance", "", "Name of the Securesign or standalone Tuf instance")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if (*repository == "") == (*repositoryURL == "") || *instance == "" || flags.NArg() != 0 {
		return fmt.Errorf("provide --instance and exactly one of --repository or --repository-url")
	}

	var readFile readRepositoryFile
	source := *repository
	if *repositoryURL != "" {
		var err error
		readFile, err = newHTTPRepository(*repositoryURL, nil)
		if err != nil {
			return err
		}
		source = *repositoryURL
	} else {
		readFile = filesystemRepository(os.DirFS(*repository))
	}
	server := http.Server{
		Addr:              *address,
		Handler:           metricsHandler(readFile, *instance),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	log.Printf("serving TUF expiration metrics for instance %q from %s on %s", *instance, source, *address)
	serve(&server, time.Second, time.Minute)
	return nil
}

func filesystemRepository(repo fs.FS) readRepositoryFile {
	return func(_ context.Context, name string) ([]byte, error) {
		return fs.ReadFile(repo, name)
	}
}

// serve allows the exporter to recover from transient listener errors.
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
